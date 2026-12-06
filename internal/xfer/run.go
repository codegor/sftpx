package xfer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"sftpx/internal/tarx"
	"sftpx/internal/transport"
)

type Done struct {
	Path  string
	Size  int64
	Mtime float64
}

type Failure struct {
	Path   string
	Kind   string
	Detail string
	Line   string
}

type Note struct {
	Path  string
	What  string
	Owner string
}

type Result struct {
	Sent        []Done
	Deleted     []string
	RmDirs      int
	Failed      []Failure
	Bytes       int64
	Elapsed     time.Duration
	Notes       []Note
	Lost        bool
	Interrupted bool
	ExitCode    int
	RootGone    bool
	ServerText  []string
}

// Hooks are called while the transfer runs. Upload calls them from a second goroutine.
type Hooks struct {
	OnBytes   func(n int64)
	OnFile    func(path string, size int64)
	OnProblem func(Failure)
	OnText    func(text string)
}

// records collects what a script reported on stderr. mu guards the fields that a second goroutine
// (the upload's tar writer) also reads.
type records struct {
	mu        sync.Mutex
	ended     bool
	root      bool
	failPaths map[string]bool
	sent      []Done
	deleted   []string
	rmdirs    int
	failed    []Failure
	notes     []Note
	text      []string
}

func newRecords() *records {
	return &records{failPaths: map[string]bool{}}
}

func (r *records) markFailed(path string) {
	r.mu.Lock()
	r.failPaths[path] = true
	r.mu.Unlock()
}

func (r *records) alreadyFailed(path string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.failPaths[path]
}

func (r *records) problem(h Hooks, f Failure) {
	r.mu.Lock()
	r.failed = append(r.failed, f)
	r.failPaths[f.Path] = true
	r.mu.Unlock()
	if h.OnProblem != nil {
		h.OnProblem(f)
	}
}

func (r *records) serverText(h Hooks, s string) {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		r.mu.Lock()
		r.text = append(r.text, line)
		r.mu.Unlock()
		if h.OnText != nil {
			h.OnText(line)
		}
	}
}

// fixFor is the hint for a folder or file the ssh user cannot write. culprit "." is the remote root.
func fixFor(rem transport.Remote, user, owner, culprit string) string {
	host, root := hostOf(rem)
	target := root
	if culprit != "." && culprit != "" {
		target = root + "/" + culprit
	}
	if ownerUser, _, _ := strings.Cut(owner, ":"); user != "" && ownerUser == user {
		return fmt.Sprintf(`fix: ssh %s "chmod u+w %s"`, host, hintQuote(target))
	}
	if user == "" {
		user = "<user>"
	}
	return fmt.Sprintf(`fix: ssh %s "sudo chown %s %s"`, host, user, hintQuote(target))
}

func fixChmod(rem transport.Remote, path string) string {
	host, root := hostOf(rem)
	return fmt.Sprintf(`fix: ssh %s "sudo chmod o+r %s"`, host, hintQuote(root+"/"+path))
}

func hostOf(rem transport.Remote) (host, root string) {
	host, _, _ = strings.Cut(rem.Describe(), ":")
	return host, filepath.ToSlash(rem.Path())
}

// hintQuote makes a path safe inside the double-quoted ssh argument of a fix hint: single quotes
// for the remote shell, then backslashes for the local double quotes.
func hintQuote(s string) string {
	safe := true
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("_./@%+=:,-", c)) {
			safe = false
			break
		}
	}
	if !safe {
		s = "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
	}
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`, "$", `\$`, "`", "\\`").Replace(s)
}

// Upload sends the planned files as one tar stream to UpScript.
func Upload(ctx context.Context, rem transport.Remote, root string, p Plan, h Hooks) (Result, error) {
	start := time.Now()
	recs := []transport.UpRecord{}
	for _, d := range p.Dirs {
		recs = append(recs, transport.UpRecord{Type: 'd', Path: d})
	}
	var files []tarx.File
	for _, it := range p.Send {
		mt := int64(it.Mtime)
		recs = append(recs, transport.UpRecord{Type: 'f', Size: it.Size, Mtime: mt, Path: it.Path})
		files = append(files, tarx.File{Path: it.Path, Local: filepath.Join(root, filepath.FromSlash(it.Path)), Size: it.Size, Mtime: mt})
	}
	for _, it := range p.Delete {
		recs = append(recs, transport.UpRecord{Type: 'x', Path: it.Path})
	}
	for _, d := range p.RmDirs {
		recs = append(recs, transport.UpRecord{Type: 'r', Path: d})
	}
	if err := transport.WriteUpHeader(io.Discard, recs); err != nil {
		return Result{}, err
	}

	rs := newRecords()
	for _, w := range p.Warn {
		if w.Kind == "link in path" {
			rs.problem(h, Failure{Path: w.Path, Kind: "link", Detail: w.Text, Line: "! " + w.Text})
			continue
		}
		rs.problem(h, Failure{Path: w.Path, Kind: "permission", Detail: w.Text,
			Line: fmt.Sprintf("! PERMISSION %s  owner %s  %s", w.Path, w.Owner, fixFor(rem, p.User, w.Owner, w.Culprit))})
	}

	var bytesSent int64
	var localErrs []tarx.LocalErr
	var streamErr error
	pr, pw := io.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := transport.WriteUpHeader(pw, recs); err != nil {
			pw.CloseWithError(err)
			streamErr = err
			return
		}
		prog := tarx.Progress{OnBytes: func(n int64) {
			bytesSent += n
			if h.OnBytes != nil {
				h.OnBytes(n)
			}
		}}
		localErrs, streamErr = tarx.WriteStream(pw, files, prog)
		for _, le := range localErrs {
			rs.markFailed(le.Path)
		}
		var changed *tarx.ErrChanged
		if errors.As(streamErr, &changed) {
			rs.markFailed(changed.Path)
		}
		pw.Close()
	}()

	rw := &transport.RecordWriter{
		OnRecord: func(r transport.Record) { upRecord(rs, rem, p.User, h, r) },
		OnText:   func(s string) { rs.serverText(h, s) },
	}
	runErr := rem.Run(ctx, transport.UpScript(rem.Path(), p.FileMode, p.DirMode), pr, io.Discard, rw)
	pr.CloseWithError(errors.New("transfer finished"))
	<-done
	rw.Flush()

	for _, le := range localErrs {
		f := Failure{Path: le.Path, Kind: "local", Detail: le.Err.Error(), Line: fmt.Sprintf("! LOCAL %s  cannot read: %v", le.Path, le.Err)}
		if errors.Is(le.Err, os.ErrPermission) {
			f = Failure{Path: le.Path, Kind: "permission", Detail: le.Err.Error(), Line: fmt.Sprintf("! PERMISSION %s  cannot read here: %v", le.Path, le.Err)}
		}
		rs.problem(h, f)
	}
	var changed *tarx.ErrChanged
	if errors.As(streamErr, &changed) {
		rs.problem(h, Failure{Path: changed.Path, Kind: "changed", Detail: "changed while being sent",
			Line: fmt.Sprintf("! CHANGED %s  changed while it was being sent; run the command again", changed.Path)})
	}
	res := finish(rs, runErr, ctx, start)
	res.Bytes = bytesSent
	return res, nil
}

func finish(rs *records, runErr error, ctx context.Context, start time.Time) Result {
	res := Result{Sent: rs.sent, Deleted: rs.deleted, RmDirs: rs.rmdirs, Failed: rs.failed,
		Notes: rs.notes, ServerText: rs.text, RootGone: rs.root, Elapsed: time.Since(start)}
	var te *transport.Error
	if errors.As(runErr, &te) {
		res.ExitCode = te.ExitCode
	}
	res.Interrupted = ctx.Err() != nil
	res.Lost = !rs.ended && !rs.root
	return res
}

func upRecord(rs *records, rem transport.Remote, user string, h Hooks, r transport.Record) {
	f := r.Fields
	switch r.Kind {
	case "PERM":
		if len(f) == 3 {
			rs.problem(h, Failure{Path: f[2], Kind: "permission", Detail: "owner " + f[0],
				Line: fmt.Sprintf("! PERMISSION %s  owner %s  %s", f[2], f[0], fixFor(rem, user, f[0], f[1]))})
		}
	case "DELFAIL":
		if len(f) == 3 {
			rs.problem(h, Failure{Path: f[2], Kind: "permission", Detail: "cannot delete",
				Line: fmt.Sprintf("! PERMISSION %s  cannot delete  owner %s  %s", f[2], f[0], fixFor(rem, user, f[0], f[1]))})
		}
	case "FAIL":
		if len(f) == 2 && !rs.alreadyFailed(f[1]) {
			rs.problem(h, Failure{Path: f[1], Kind: "server", Detail: f[0], Line: fmt.Sprintf("! FAILED %s  %s", f[1], f[0])})
		}
	case "OK":
		if len(f) == 3 {
			size, _ := strconv.ParseInt(f[0], 10, 64)
			mtime, _ := strconv.ParseFloat(f[1], 64)
			rs.sent = append(rs.sent, Done{Path: f[2], Size: size, Mtime: mtime})
			if h.OnFile != nil {
				h.OnFile(f[2], size)
			}
		}
	case "NOTE":
		if len(f) == 3 {
			rs.notes = append(rs.notes, Note{Path: f[2], What: f[0], Owner: f[1]})
			if h.OnProblem != nil {
				h.OnProblem(Failure{Path: f[2], Kind: "note", Line: fmt.Sprintf(
					"! NOTE %s  content arrived, but the server %s could not be set (owner %s)  %s",
					f[2], f[0], f[1], fixFor(rem, user, "", f[2]))})
			}
		}
	case "DEL":
		if len(f) == 1 {
			rs.deleted = append(rs.deleted, f[0])
		}
	case "RMDIR":
		rs.rmdirs++
	case "TARERR":
		rs.serverText(h, "tar: "+strings.Join(f, "\t"))
	case "ROOT":
		rs.root = true
	case "END":
		rs.ended = true
	}
}

// Download runs DownScript for the planned files, extracts the tar stream, then deletes the planned local files.
func Download(ctx context.Context, rem transport.Remote, root string, p Plan, h Hooks) (Result, error) {
	start := time.Now()
	var paths []string
	want := map[string]tarx.Want{}
	for _, it := range p.Send {
		paths = append(paths, it.Path)
		want[it.Path] = tarx.Want{Size: it.Size, Mtime: it.Mtime}
	}
	var req bytes.Buffer
	if err := transport.WriteDownHeader(&req, paths); err != nil {
		return Result{}, err
	}
	rs := newRecords()
	for _, w := range p.Warn {
		kind := "invalid-name"
		if w.Kind == "case clash" {
			kind = "case-clash"
		}
		rs.problem(h, Failure{Path: w.Path, Kind: kind, Detail: w.Text, Line: "! " + w.Text})
	}
	for _, d := range p.Dirs {
		if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(d)), 0o755); err != nil {
			rs.problem(h, Failure{Path: d, Kind: "local", Detail: err.Error(), Line: fmt.Sprintf("! LOCAL %s  cannot create folder: %v", d, err)})
		}
	}

	pr, pw := io.Pipe()
	var runErr error
	done := make(chan struct{})
	rw := &transport.RecordWriter{
		OnRecord: func(r transport.Record) { downRecord(rs, rem, h, r) },
		OnText:   func(s string) { rs.serverText(h, s) },
	}
	go func() {
		defer close(done)
		runErr = rem.Run(ctx, transport.DownScript(rem.Path()), &req, pw, rw)
		pw.CloseWithError(runErr)
	}()

	var bytesGot int64
	got, werrs, streamErr := tarx.Extract(pr, root, want, p.GOOS, tarx.ReadProgress{
		OnBytes: func(n int64) {
			bytesGot += n
			if h.OnBytes != nil {
				h.OnBytes(n)
			}
		},
		OnFile: func(g tarx.Got) {
			if h.OnFile != nil {
				h.OnFile(g.Path, g.Size)
			}
		},
	})
	io.Copy(io.Discard, pr)
	<-done
	rw.Flush()

	for _, we := range werrs {
		f := Failure{Path: we.Path, Kind: "local", Detail: we.Err.Error(), Line: fmt.Sprintf("! LOCAL %s  %v", we.Path, we.Err)}
		switch {
		case errors.Is(we.Err, os.ErrPermission):
			f = Failure{Path: we.Path, Kind: "permission", Detail: we.Err.Error(), Line: fmt.Sprintf("! PERMISSION %s  cannot write here: %v", we.Path, we.Err)}
		case errors.Is(we.Err, tarx.ErrInvalidName):
			f = Failure{Path: we.Path, Kind: "invalid-name", Detail: we.Err.Error(), Line: fmt.Sprintf("! FAILED %s  Windows cannot create this name", we.Path)}
		}
		rs.problem(h, f)
	}
	for _, g := range got {
		rs.sent = append(rs.sent, Done{Path: g.Path, Size: g.Size, Mtime: g.Mtime})
	}
	// A ROOT run has no stream, so its error is the script's exit 3 and not a cut. A run with END
	// whose stream is cut is still lost.
	lost := !rs.root && (!rs.ended || streamErr != nil)
	if !lost && !rs.root && ctx.Err() == nil {
		arrived := map[string]bool{}
		for _, g := range got {
			arrived[g.Path] = true
		}
		for _, it := range p.Send {
			if !arrived[it.Path] && !rs.alreadyFailed(it.Path) {
				rs.problem(h, Failure{Path: it.Path, Kind: "server", Detail: "not in the stream",
					Line: fmt.Sprintf("! FAILED %s  not in the stream from the server", it.Path)})
			}
		}
	}

	res := finish(rs, runErr, ctx, start)
	res.Bytes = bytesGot
	res.Lost = lost
	if !res.Lost && !res.Interrupted && !res.RootGone {
		for _, it := range p.Delete {
			local := filepath.Join(root, filepath.FromSlash(it.Path))
			if err := os.Remove(local); err != nil {
				res.Failed = append(res.Failed, Failure{Path: it.Path, Kind: "local", Detail: err.Error(),
					Line: fmt.Sprintf("! LOCAL %s  cannot delete: %v", it.Path, err)})
				continue
			}
			res.Deleted = append(res.Deleted, it.Path)
		}
		for _, d := range p.RmDirs {
			if os.Remove(filepath.Join(root, filepath.FromSlash(d))) == nil {
				res.RmDirs++
			}
		}
	}
	return res, nil
}

func downRecord(rs *records, rem transport.Remote, h Hooks, r transport.Record) {
	f := r.Fields
	switch r.Kind {
	case "PERMREAD":
		if len(f) == 2 {
			rs.problem(h, Failure{Path: f[1], Kind: "permission", Detail: "cannot read",
				Line: fmt.Sprintf("! PERMISSION %s  cannot read  owner %s  %s", f[1], f[0], fixChmod(rem, f[1]))})
		}
	case "GONE":
		if len(f) == 1 {
			rs.problem(h, Failure{Path: f[0], Kind: "server", Detail: "no longer on the server", Line: fmt.Sprintf("! FAILED %s  no longer on the server", f[0])})
		}
	case "TYPE":
		if len(f) == 1 {
			rs.problem(h, Failure{Path: f[0], Kind: "server", Detail: "not a regular file", Line: fmt.Sprintf("! FAILED %s  is no longer a regular file", f[0])})
		}
	case "TARERR":
		rs.serverText(h, "tar: "+strings.Join(f, "\t"))
	case "ROOT":
		rs.root = true
	case "END":
		rs.ended = true
	}
}
