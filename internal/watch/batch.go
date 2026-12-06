package watch

import (
	"context"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"sftpx/internal/scan"
	"sftpx/internal/state"
	"sftpx/internal/xfer"
)

const (
	checkDefaultMax = 20000
	logFileLines    = 20
	logSkipLines    = 5
)

var errLost = errors.New("connection lost")

// jobResult is what a worker hands back. The engine applies it on its own goroutine; the worker never touches
// the engine's maps.
type jobResult struct {
	kind          string
	n             int
	err           error
	failed        bool
	reason        string
	connection    bool
	advance       map[string]*Sig
	keep          map[string]bool
	problems      []state.WatchProblem
	clearProblems []string
	memConflicts  []string
	requeue       bool
	holdDeletes   []string
	holdDirs      []string
	retry         []string
	sentN         int
	deletedN      int
	unconfirmed   int
	carry         int
}

func openSet(root string, mem map[string]bool) map[string]bool {
	out := map[string]bool{}
	for _, p := range state.ListConflicts(root) {
		out[p] = true
	}
	for p := range mem {
		out[p] = true
	}
	return out
}

func sigPtr(en scan.Entry, here bool) *Sig {
	if !here {
		return nil
	}
	s := sigOf(en)
	return &s
}

// checkPaths asks the server for paths in chunks of Settings.MaxCheck.
func (e *Engine) checkPaths(ctx context.Context, paths []string) (map[string]xfer.ServerFile, error) {
	out := map[string]xfer.ServerFile{}
	limit := e.d.Settings.MaxCheck
	if limit <= 0 {
		limit = checkDefaultMax
	}
	for i := 0; i < len(paths); i += limit {
		end := min(i+limit, len(paths))
		cr, err := e.d.Server.Check(ctx, paths[i:end])
		if err != nil {
			return nil, err
		}
		if cr.Lost {
			return nil, errLost
		}
		for p, f := range cr.Files {
			out[p] = f
		}
	}
	return out, nil
}

func (e *Engine) planUpload(send []xfer.Item, del []xfer.Item, dirs, rmdirs []string) xfer.Plan {
	return xfer.Plan{Dir: xfer.Up, Mode: "compare", Send: send, Delete: del, Dirs: dirs, RmDirs: rmdirs,
		User: e.d.Server.User(), FileMode: e.d.Settings.FileMode, DirMode: e.d.Settings.DirMode}
}

// batch is one run of table 7.4 for the whole project.
func (e *Engine) batch(ctx context.Context, j job) jobResult {
	s := e.d.Settings
	started := e.now()
	r := jobResult{kind: "batch", n: j.n, advance: map[string]*Sig{}, keep: map[string]bool{}}
	man, merr := state.LoadManifest(e.d.Root)
	if merr != nil {
		e.d.Log.Detail("cannot read .sftpx/manifest: " + merr.Error())
	}
	open := openSet(e.d.Root, j.mem)

	local, err := e.d.FS.Scan()
	if err != nil {
		r.failed, r.reason = true, "cannot scan the project ("+err.Error()+")"
		return r
	}
	lmap := make(map[string]scan.Entry, len(local))
	for _, en := range local {
		lmap[en.Path] = en
	}
	var cands []string
	for p, en := range lmap {
		if old, ok := e.synced[p]; !ok || old != sigOf(en) {
			cands = append(cands, p)
		}
	}
	for p := range e.synced {
		if _, ok := lmap[p]; !ok {
			cands = append(cands, p)
		}
	}
	sort.Strings(cands)

	var dirs, rmdirs, files []string
	for _, p := range cands {
		en, here := lmap[p]
		old, known := e.synced[p]
		isDir := (here && en.Type == 'd') || (!here && known && old.Type == 'd')
		if !isDir {
			files = append(files, p)
			continue
		}
		switch {
		case here:
			if !known {
				dirs = append(dirs, p)
			}
			r.advance[p] = &Sig{Type: 'd'}
		case s.Delete:
			rmdirs = append(rmdirs, p)
			r.advance[p] = nil
		default:
			r.advance[p] = nil
		}
	}

	cur := map[string]scan.Entry{}
	var absent []string
	anyFile := false
	for _, p := range files {
		en, ok := lmap[p]
		if !ok {
			absent = append(absent, p)
			continue
		}
		cur[p] = en
		if en.Type == 'f' {
			anyFile = true
		}
	}
	if anyFile || len(absent) > 0 {
		if err := e.d.Clock.Sleep(ctx, s.StableGap); err != nil {
			return e.cancelled(r)
		}
	}
	var waitingNow []string
	waitSet := map[string]bool{}
	for _, p := range files {
		en, ok := lmap[p]
		if !ok || en.Type != 'f' {
			continue
		}
		now2, here2, serr := e.d.FS.Stat(p)
		if serr != nil || !here2 || now2.Size != en.Size || now2.Mtime != en.Mtime {
			waitingNow = append(waitingNow, p)
			waitSet[p] = true
			if !e.warned[p] {
				e.warned[p] = true
				e.d.Log.Info("waiting: " + p + " is still changing")
			}
			delete(cur, p)
			continue
		}
		cur[p] = now2
	}
	if len(absent) > 0 {
		back, serr := e.namesPresent(absent)
		if ctx.Err() != nil {
			return e.cancelled(r)
		}
		if serr != nil {
			r.failed, r.reason = true, "cannot scan the project ("+serr.Error()+")"
			return r
		}
		for _, p := range absent {
			if !back[p] {
				continue
			}
			waitingNow = append(waitingNow, p)
			waitSet[p] = true
			if !e.warned[p] {
				e.warned[p] = true
				e.d.Log.Info("waiting: " + p + " is still changing")
			}
		}
	}
	r.requeue = len(waitingNow) > 0

	var checkList []string
	for _, p := range files {
		if waitSet[p] || open[p] {
			continue
		}
		en, here := cur[p]
		_, has := man.Get(p)
		if (!here && has && s.Delete) || (here && en.Type == 'f') {
			checkList = append(checkList, p)
		}
	}
	server, err := e.checkPaths(ctx, checkList)
	if ctx.Err() != nil {
		return e.cancelled(r)
	}
	if err != nil {
		r.failed, r.connection, r.reason = true, true, "connection lost while checking the server ("+err.Error()+")"
		r.carry = len(files)
		return r
	}

	var send, deletes []xfer.Item
	sendSig := map[string]Sig{}
	deleteOK := map[string]bool{}
	var heldN, echoN, conflictN int
	skipLines := map[string]int{}
	for _, p := range files {
		if waitSet[p] {
			continue
		}
		en, here := cur[p]
		rec, has := man.Get(p)
		sf, sHere := server[p]
		_, known := e.synced[p]
		in := Input{Local: en, LocalHere: here, Synced: known, Manifest: rec, HasManifest: has,
			Server: sf, ServerHere: sHere, Held: open[p]}
		v := Decide(in, s)
		cur0 := sigPtr(en, here)
		switch v.Action {
		case ActHold:
			heldN++
		case ActNone:
			r.advance[p] = cur0
		case ActSkip:
			r.advance[p] = cur0
			skipLines[v.Note]++
			if skipLines[v.Note] <= logSkipLines {
				e.d.Log.Info(skipWord(v.Note) + " " + p + "  (" + v.Note + ")")
			}
		case ActSend:
			reason := "new"
			if known {
				reason = "update"
			}
			send = append(send, xfer.Item{Path: p, Size: en.Size, Mtime: en.Mtime, Reason: reason})
			sendSig[p] = sigOf(en)
		case ActEcho:
			echoN++
			man.Set(p, state.Rec{Size: sf.Size, Mtime: sf.Mtime})
			r.advance[p] = cur0
		case ActDelete:
			deletes = append(deletes, xfer.Item{Path: p, Size: rec.Size, Mtime: rec.Mtime, Reason: "only on this side"})
		case ActForget:
			man.Delete(p)
			r.advance[p] = nil
		case ActConflict:
			conflictN++
			e.recordConflict(&r, p, v.Reason)
			r.advance[p] = cur0
		}
	}
	for note, n := range skipLines {
		if n > logSkipLines {
			e.d.Log.Info(fmt.Sprintf("... and %d more skipped (%s)", n-logSkipLines, note))
		}
	}

	if len(deletes) > s.DeleteMax {
		for _, it := range deletes {
			r.holdDeletes = append(r.holdDeletes, it.Path)
			r.advance[it.Path] = nil
			r.keep[it.Path] = true
		}
		deletes = nil
		r.holdDirs = rmdirs
		for _, d := range rmdirs {
			r.keep[d] = true
		}
		rmdirs = nil
	} else {
		for _, it := range deletes {
			deleteOK[it.Path] = true
		}
	}

	ancestors := map[string]bool{}
	for _, it := range send {
		for d := parentOf(it.Path); d != "."; d = parentOf(d) {
			ancestors[d] = true
		}
	}
	have := map[string]bool{}
	for _, d := range dirs {
		have[d] = true
	}
	for d := range ancestors {
		if _, ok := lmap[d]; ok && !have[d] {
			if _, known := e.synced[d]; !known {
				dirs = append(dirs, d)
			}
			have[d] = true
		}
	}
	sort.Slice(dirs, func(i, j int) bool { return depthLess(dirs[i], dirs[j]) })
	sort.Slice(rmdirs, func(i, j int) bool { return depthGreater(rmdirs[i], rmdirs[j]) })

	if echoN > 0 {
		e.d.Log.Info(fmt.Sprintf("already on the server: %s, not sent again", nFiles(echoN)))
	}
	if heldN > 0 {
		e.d.Log.Info(fmt.Sprintf("held back: %s with an open conflict (sftpx status lists them)", nFiles(heldN)))
	}

	skipped := skipCount(skipLines)
	if len(send)+len(deletes)+len(dirs)+len(rmdirs) == 0 {
		r.carry = len(waitingNow)
		if skipped+conflictN > 0 {
			e.d.Log.Info(doneLine(j.n, nil, 0, skipped, conflictN, e.now().Sub(started)))
		} else {
			e.d.Log.Detail(fmt.Sprintf("batch %d: no change to send (%d path(s) checked)", j.n, len(cands)))
		}
		e.finishManifest(man)
		return r
	}

	var total int64
	for _, it := range send {
		total += it.Size
	}
	var parts []string
	if len(send) > 0 {
		parts = append(parts, fmt.Sprintf("sending %s, %s", nFiles(len(send)), sizeText(total)))
	}
	if len(deletes) > 0 {
		parts = append(parts, fmt.Sprintf("delete %s", nFiles(len(deletes))))
	}
	if len(parts) == 0 {
		parts = append(parts, "update folders")
	}
	e.d.Log.Info(fmt.Sprintf("batch %d: %s", j.n, strings.Join(parts, ", ")))
	res, uerr := e.upload(ctx, e.planUpload(send, deletes, dirs, rmdirs), total, len(send))
	if uerr != nil {
		r.failed, r.reason = true, "server ("+uerr.Error()+")"
		r.carry = len(send) + len(deletes)
		return r
	}

	r.sentN = len(res.Sent)
	r.deletedN = len(res.Deleted)
	for _, d := range res.Sent {
		r.keep[d.Path] = true
		man.Set(d.Path, state.Rec{Size: d.Size, Mtime: d.Mtime})
		sig, ok := sendSig[d.Path]
		if !ok {
			sig = Sig{Type: 'f', Size: d.Size, Mtime: d.Mtime}
		}
		r.advance[d.Path] = &sig
		r.clearProblems = append(r.clearProblems, d.Path)
	}
	for _, p := range res.Deleted {
		r.keep[p] = true
		man.Delete(p)
		r.advance[p] = nil
	}
	for _, f := range res.Failed {
		r.keep[f.Path] = true
	}
	e.applyFailures(&r, res, sendSig, deleteOK)
	e.logDeleted(res.Deleted)
	if ctx.Err() != nil && (res.Lost || res.Interrupted) {
		r.unconfirmed = len(send) - len(res.Sent)
	}
	if res.Lost {
		r.failed, r.connection = true, true
		r.reason = "connection lost after " + fmt.Sprintf("%d of %d file(s) were confirmed", len(res.Sent), len(send))
	}
	if res.Interrupted {
		r.failed = true
		r.reason = fmt.Sprintf("interrupted: %d of %d file(s) were confirmed before the stop", len(res.Sent), len(send))
	}
	if res.RootGone {
		r.failed = true
		r.reason = fmt.Sprintf(`cannot use the remote folder %s (check "remotePath" in the config)`, e.d.Server.Describe())
	}
	for _, it := range send {
		if _, ok := r.advance[it.Path]; !ok {
			r.carry++
		}
	}
	for _, it := range deletes {
		if _, ok := r.advance[it.Path]; !ok && deleteOK[it.Path] {
			r.carry++
		}
	}
	r.carry += len(waitingNow)
	e.finishManifest(man)

	if len(res.Sent)+len(res.Deleted)+skipped+conflictN > 0 {
		e.d.Log.Info(doneLine(j.n, res.Sent, len(res.Deleted), skipped, conflictN, e.now().Sub(started)))
	}
	return r
}

// namesPresent scans again and reports which of paths exist under exactly that name. A single lstat cannot
// answer this: on a case-insensitive disk it finds C.txt for c.txt, and below a folder that became a file it
// fails with ENOTDIR. Either would keep a deleted path waiting for ever.
func (e *Engine) namesPresent(paths []string) (map[string]bool, error) {
	entries, err := e.d.FS.Scan()
	if err != nil {
		return nil, err
	}
	want := make(map[string]bool, len(paths))
	for _, p := range paths {
		want[p] = true
	}
	out := map[string]bool{}
	for _, en := range entries {
		if want[en.Path] {
			out[en.Path] = true
		}
	}
	return out, nil
}

func (e *Engine) cancelled(r jobResult) jobResult {
	r.failed, r.reason = true, "stopped"
	return r
}

func (e *Engine) finishManifest(man *state.Manifest) {
	if err := man.Save(e.d.Root); err != nil {
		e.d.Log.Detail("cannot write .sftpx/manifest: " + err.Error())
	}
}

// recordConflict writes the open conflict, reports it once and keeps it in memory when the file cannot hold it.
func (e *Engine) recordConflict(r *jobResult, p, reason string) {
	err := state.AddConflict(e.d.Root, p, e.now())
	if errors.Is(err, state.ErrUnlistable) {
		r.memConflicts = append(r.memConflicts, p)
	} else if err != nil {
		e.d.Log.Detail("cannot write .sftpx/conflicts: " + err.Error())
	}
	e.d.Notify.Conflict(p)
	e.d.Log.Problem(fmt.Sprintf(`! CONFLICT %s  %s  see: sftpx diff "%s"`, p, reason, p))
	q := `"` + strings.ReplaceAll(p, `"`, `\"`) + `"`
	if reason == reasonFolder {
		if !e.folderHint {
			e.folderHint = true
			e.d.Log.Problem("  hint: remove the server folder or link " + q + " by hand, then sftpx up -f " + q)
		}
		return
	}
	if !e.hintShown {
		e.hintShown = true
		e.d.Log.Problem("  hint: sftpx up -f " + q + " keeps your local file; sftpx down -f " + q + " takes the server file")
	}
}

// applyFailures stores the per-file problems of an upload. Changed and local failures stay pending. A failed
// delete is reported once and advanced: the local file is gone either way.
func (e *Engine) applyFailures(r *jobResult, res xfer.Result, sendSig map[string]Sig, deleting map[string]bool) {
	for _, f := range res.Failed {
		switch f.Kind {
		case "note":
			e.d.Log.Problem(f.Line)
		case "changed", "local":
			delete(r.advance, f.Path)
			r.requeue = true
			if !e.warned[f.Path] {
				e.warned[f.Path] = true
				e.d.Log.Problem(f.Line)
			}
		default:
			if sig, ok := sendSig[f.Path]; ok {
				r.advance[f.Path] = &sig
			} else if deleting[f.Path] {
				r.advance[f.Path] = nil
			}
			r.problems = append(r.problems, state.WatchProblem{Path: f.Path, Kind: f.Kind, Text: f.Line})
			e.d.Log.Problem(f.Line)
			e.d.Notify.Problem(f.Path, f.Kind, f.Line)
		}
	}
}

// logDeleted writes the "deleted" line of each confirmed delete, capped like the sent lines.
func (e *Engine) logDeleted(paths []string) {
	for i, p := range paths {
		if i == logFileLines {
			e.d.Log.Info(fmt.Sprintf("  ... and %d more", len(paths)-logFileLines))
			return
		}
		e.d.Log.Info("  deleted " + p)
	}
}

// doneLine is the end line of a batch; a part that is zero is left out.
func doneLine(n int, sent []xfer.Done, deleted, skipped, conflicts int, took time.Duration) string {
	var parts []string
	if len(sent) > 0 {
		parts = append(parts, fmt.Sprintf("sent %s %s", nFiles(len(sent)), sizeText(sumDone(sent))))
	}
	if deleted > 0 {
		parts = append(parts, fmt.Sprintf("deleted %d", deleted))
	}
	if skipped > 0 {
		parts = append(parts, fmt.Sprintf("skipped %d", skipped))
	}
	if conflicts > 0 {
		parts = append(parts, fmt.Sprintf("conflicts %d", conflicts))
	}
	if len(parts) == 0 {
		parts = append(parts, "nothing sent")
	}
	return fmt.Sprintf("batch %d done: %s in %d ms", n, strings.Join(parts, ", "), took.Milliseconds())
}

// upload sends one plan on the connection, with the heartbeat and the server text.
func (e *Engine) upload(ctx context.Context, p xfer.Plan, total int64, nfiles int) (xfer.Result, error) {
	var sent atomic.Int64
	var fileLines int
	hooks := xfer.Hooks{
		OnBytes: func(n int64) { sent.Add(n) },
		OnFile: func(path string, size int64) {
			fileLines++
			if fileLines <= logFileLines {
				e.d.Log.Info("  sent " + path + "  " + sizeText(size))
			}
		},
		// Only a note is printed here: every other failure comes back in Result.Failed and applyFailures prints
		// it once, with the once-per-path rule for changed files.
		OnProblem: func(f xfer.Failure) {
			if f.Kind == "note" {
				e.d.Log.Problem(f.Line)
			}
		},
		OnText: func(text string) { e.d.Log.Detail("server: " + text) },
	}
	done := make(chan struct{})
	ticker := e.d.Clock.NewTicker(e.d.Settings.Heartbeat)
	go func() {
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				e.d.Log.Info(fmt.Sprintf("still sending: %s of %s (%s)", sizeText(sent.Load()), sizeText(total), nFiles(nfiles)))
			}
		}
	}()
	res, err := e.d.Server.Upload(ctx, p, hooks)
	ticker.Stop()
	close(done)
	if fileLines > logFileLines {
		e.d.Log.Info(fmt.Sprintf("  ... and %d more", fileLines-logFileLines))
	}
	return res, err
}

func skipWord(note string) string {
	for _, w := range []string{"create", "update", "delete"} {
		if strings.Contains(note, w) {
			return "skipped " + w
		}
	}
	return "skipped"
}

func skipCount(m map[string]int) int {
	n := 0
	for _, v := range m {
		n += v
	}
	return n
}

func sumDone(items []xfer.Done) int64 {
	var n int64
	for _, it := range items {
		n += it.Size
	}
	return n
}

func parentOf(p string) string {
	return path.Dir(p)
}

func depthLess(a, b string) bool {
	if strings.Count(a, "/") != strings.Count(b, "/") {
		return strings.Count(a, "/") < strings.Count(b, "/")
	}
	return a < b
}

func depthGreater(a, b string) bool {
	if strings.Count(a, "/") != strings.Count(b, "/") {
		return strings.Count(a, "/") > strings.Count(b, "/")
	}
	return a < b
}

func itemPaths(items []xfer.Item) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.Path)
	}
	return out
}

// deleteRun runs the answer "yes" of the delete gate: fresh local check, fresh server check, then the deletes
// and the folders the held batch left behind. Only a connection loss puts paths back into the question; a
// failed delete is reported once and advanced (7.8).
func (e *Engine) deleteRun(ctx context.Context, j job) jobResult {
	r := jobResult{kind: "delete", advance: map[string]*Sig{}, keep: map[string]bool{}}
	man, _ := state.LoadManifest(e.d.Root)
	open := openSet(e.d.Root, j.mem)
	here, serr := e.namesPresent(append(append([]string{}, j.paths...), j.dirs...))
	if serr != nil {
		r.failed, r.retry, r.holdDirs = true, j.paths, j.dirs
		r.reason = "cannot scan the project (" + serr.Error() + ")"
		return r
	}
	var keep []string
	var back, conflictDrop, gone int
	for _, p := range j.paths {
		if here[p] {
			back++
			continue
		}
		if open[p] {
			conflictDrop++
			continue
		}
		keep = append(keep, p)
	}
	server, err := e.checkPaths(ctx, keep)
	if err != nil || ctx.Err() != nil {
		r.failed, r.connection, r.retry = true, true, keep
		r.holdDirs = j.dirs
		r.reason = "connection lost while checking the server"
		return r
	}
	ds := e.d.Settings
	ds.Delete = true
	var del []xfer.Item
	for _, p := range keep {
		rec, has := man.Get(p)
		sf, here := server[p]
		v := Decide(Input{HasManifest: has, Manifest: rec, Server: sf, ServerHere: here}, ds)
		switch v.Action {
		case ActForget:
			man.Delete(p)
			gone++
		case ActConflict:
			e.recordConflict(&r, p, v.Reason)
			conflictDrop++
		case ActDelete:
			del = append(del, xfer.Item{Path: p, Size: rec.Size, Mtime: rec.Mtime, Reason: "only on this side"})
		}
	}
	var rmdirs []string
	for _, d := range j.dirs {
		if !here[d] {
			rmdirs = append(rmdirs, d)
		}
	}
	sort.Slice(rmdirs, func(a, b int) bool { return depthGreater(rmdirs[a], rmdirs[b]) })
	dropped := back + conflictDrop + gone
	if len(del) > 0 || len(rmdirs) > 0 {
		delSet := map[string]bool{}
		for _, it := range del {
			delSet[it.Path] = true
		}
		res, uerr := e.upload(ctx, e.planUpload(nil, del, nil, rmdirs), 0, 0)
		if uerr != nil {
			r.failed, r.reason = true, "server ("+uerr.Error()+")"
			r.retry = itemPaths(del)
			r.holdDirs = j.dirs
			return r
		}
		deleted := map[string]bool{}
		for _, p := range res.Deleted {
			deleted[p] = true
			man.Delete(p)
			r.clearProblems = append(r.clearProblems, p)
		}
		r.deletedN = len(res.Deleted)
		e.applyFailures(&r, res, nil, delSet)
		e.logDeleted(res.Deleted)
		if res.Lost || res.Interrupted {
			for _, it := range del {
				if !deleted[it.Path] {
					r.retry = append(r.retry, it.Path)
				}
			}
			r.holdDirs = j.dirs
			r.failed, r.connection = true, res.Lost
			r.reason = "stopped during the deletes"
			if res.Lost {
				r.reason = "connection lost during the deletes"
			}
		}
		e.d.Log.Info(fmt.Sprintf("deletes confirmed: %s", nFiles(len(res.Deleted))) + droppedText(dropped, conflictDrop, gone, back))
	} else if dropped > 0 {
		e.d.Log.Info("deletes confirmed: 0 file(s)" + droppedText(dropped, conflictDrop, gone, back))
	}
	if err := man.Save(e.d.Root); err != nil {
		e.d.Log.Detail("cannot write .sftpx/manifest: " + err.Error())
	}
	return r
}

func droppedText(dropped, conflict, gone, back int) string {
	if dropped == 0 {
		return ""
	}
	return fmt.Sprintf(" (%d dropped: %d conflict, %d already gone, %d back on disk)", dropped, conflict, gone, back)
}

// redial is the reconnect job; the server dials again only when the process is gone.
func (e *Engine) redial(ctx context.Context) jobResult {
	return jobResult{kind: "redial", err: e.d.Server.Redial(ctx)}
}
