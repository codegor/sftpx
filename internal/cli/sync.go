package cli

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"sftpx/internal/scan"
	"sftpx/internal/state"
	"sftpx/internal/transport"
	"sftpx/internal/xfer"
)

const syncFlagsHelp = `flags:
  -n            dry run: show the plan, change nothing
  -y            do not ask y/N
  -f            also replace newer files and files in conflict
  --all         stream mode on the whole scope: overwrite, compare nothing
  --delete      also delete files that exist only on the other side
  --json        one JSON document on stdout
`

func (e *env) cmdUp(args []string) (int, error) {
	return e.cmdSync(xfer.Up, args)
}

func (e *env) cmdDown(args []string) (int, error) {
	return e.cmdSync(xfer.Down, args)
}

var terminalCheck = isTerminal

// interactive: stdin is a terminal. SFTPX_TEST_TTY=1 makes it one, so the question can be tested.

func interactive(stdin io.Reader) bool {
	return os.Getenv("SFTPX_TEST_TTY") == "1" || terminalCheck(stdin)
}

func readYes(in *bufio.Reader) bool {
	line, _ := in.ReadString('\n')
	answer := strings.ToLower(strings.TrimSpace(line))
	return answer == "y" || answer == "yes"
}

// syncOpts are the flags of up and down. confirm (browse only) always shows the plan and asks, also in stream
// mode; where is the chosen path below the remote folder ("" = the whole folder). tty (browse only) says that the
// stdin before it was wrapped is a terminal: the wrapped reader is never an *os.File, so it cannot be asked.
type syncOpts struct {
	dry, yes, force, all, del, asJSON bool
	confirm                           bool
	tty                               bool
	where                             string
}

type syncRun struct {
	dir     xfer.Direction
	proj    *project
	rem     transport.Remote
	plan    xfer.Plan
	listing scan.Listing
	dry     bool
	all     bool
	force   bool
	asJSON  bool
}

func (e *env) cmdSync(dir xfer.Direction, args []string) (int, error) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return e.cmdSyncCtx(ctx, dir, args)
}

// cmdSyncCtx is cmdSync with the context that ends the transfer (an interrupt, or the deadline of `wait --timeout`).
func (e *env) cmdSyncCtx(ctx context.Context, dir xfer.Direction, args []string) (int, error) {
	name := string(dir)
	fs := newFlags(name)
	dry := fs.Bool("n", false, "")
	yes := fs.Bool("y", false, "")
	force := fs.Bool("f", false, "")
	all := fs.Bool("all", false, "")
	del := fs.Bool("delete", false, "")
	asJSON := fs.Bool("json", false, "")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return e.argErr(name, fs, args, err)
	}
	if *all && *del {
		return 2, errors.New("--all and --delete cannot be combined (use --delete alone; add -f to overwrite newer files)")
	}
	return e.runSync(ctx, dir, syncOpts{dry: *dry, yes: *yes, force: *force, all: *all, del: *del, asJSON: *asJSON}, pos)
}

// runSync is the transfer of up and down: plan, question, transfer and summary. browse calls it with confirm.
func (e *env) runSync(ctx context.Context, dir xfer.Direction, o syncOpts, pos []string) (int, error) {
	name := string(dir)
	dry, yes, force, all, del, asJSON := &o.dry, &o.yes, &o.force, &o.all, &o.del, &o.asJSON
	p, err := loadProject()
	if err != nil {
		return 2, err
	}
	scopes, err := p.scopes(pos)
	if err != nil {
		return 2, err
	}
	tty := o.tty || interactive(e.stdin)
	if !tty && !*yes && !*dry {
		var risky []string
		if *force {
			risky = append(risky, "-f")
		}
		if *all {
			risky = append(risky, "--all")
		}
		if *del {
			risky = append(risky, "--delete")
		}
		if len(risky) > 0 {
			return 2, fmt.Errorf("refused without a terminal: %s need -y too (an agent must not use them unasked)", strings.Join(risky, ", "))
		}
	}

	rem, err := p.connect()
	if err != nil {
		return 1, err
	}
	local, err := scan.Local(p.root, p.matcher)
	if err != nil {
		return 1, err
	}
	in := bufio.NewReader(e.stdin)
	listing, err := e.syncListing(p, rem, dir, scopes, !*all)
	if err != nil {
		return 1, err
	}
	if dir == xfer.Down && listing.Missing {
		if *dry {
			return 1, fmt.Errorf("remote folder does not exist: %s%s", rem.Describe(), missingRootHint)
		}
		if err := e.makeMissingRoot(ctx, rem, p.cfg.RelFile(), in, *yes, tty, *asJSON); err != nil {
			return 1, err
		}
		if *asJSON {
			return 0, writeJSON(e.stdout, jsonSyncDoc{Command: name, Status: "nothing", Project: p.cfg.Name, Remote: rem.Describe(), Created: true})
		}
		fmt.Fprintln(e.stdout, "done: nothing to download, the remote folder is empty")
		return 0, nil
	}
	if err := p.checkMatches(pos, scopes, local, listing); err != nil {
		return 2, err
	}
	if dir == xfer.Up && !*del && countFiles(local, scopes) == 0 {
		fmt.Fprintf(e.stdout, "done: nothing to up, no local files in %s\n", scopeText(pos))
		return 0, nil
	}

	man, merr := state.LoadManifest(p.root)
	if merr != nil {
		fmt.Fprintf(e.stderr, "note: cannot read .sftpx/manifest: %v\n", merr)
	}
	opts := xfer.Options{Dir: dir, Force: *force, All: *all, Delete: *del, TolSec: p.cfg.MtimeToleranceSec,
		Scopes: scopes, User: listing.User, GOOS: runtime.GOOS}
	plan, err := xfer.BuildPlan(local, listing, man, state.ListConflicts(p.root), opts)
	if err != nil {
		return 2, fmt.Errorf("refusing: %v (add -f if you really mean it)", err)
	}
	plan.FileMode, plan.DirMode = p.cfg.FileMode, p.cfg.DirMode
	run := &syncRun{dir: dir, proj: p, rem: rem, plan: plan, listing: listing, dry: *dry, all: *all, force: *force, asJSON: *asJSON}
	desc := rem.Describe()
	from := desc
	if o.where != "" {
		from = strings.TrimSuffix(desc, "/") + "/" + o.where
	}
	if o.confirm {
		fmt.Fprintf(e.stdout, "browse: download %s -> %s\n", from, filepath.Join(p.root, filepath.FromSlash(o.where)))
	}

	if len(plan.Send)+len(plan.Delete)+len(plan.Warn) == 0 {
		status := "nothing to " + name + ", all files are the same"
		if len(plan.Skip) > 0 {
			status = fmt.Sprintf("nothing to %s, %s skipped (newer on the other side or in conflict; -f overwrites them)", name, nFiles(len(plan.Skip)))
		}
		if *asJSON {
			return 0, writeJSON(e.stdout, run.doc("nothing", nil))
		}
		fmt.Fprintln(e.stdout, "done: "+status)
		return 0, nil
	}

	if (plan.Mode == "compare" || o.confirm) && !*asJSON {
		printPlan(e.stdout, plan, from, dir, *all)
	}
	if *dry {
		if *asJSON {
			return 0, writeJSON(e.stdout, run.doc("dry-run", nil))
		}
		if plan.Mode == "compare" {
			fmt.Fprintln(e.stdout, "dry run: nothing was changed")
		} else {
			fmt.Fprintf(e.stdout, "dry run: would %s %s (stream mode)\n", name, summaryOf(plan))
		}
		return 0, nil
	}

	if (plan.Mode == "compare" || o.confirm) && !*yes {
		if !tty {
			if *asJSON {
				if err := writeJSON(e.stdout, run.doc("needs-confirmation", nil)); err != nil {
					return 2, err
				}
			}
			return 2, errors.New("needs confirmation: add -y")
		}
		fmt.Fprint(e.stderr, question(plan, from, dir, *all))
		if !readYes(in) {
			cancelled := "cancelled, nothing was sent"
			if dir == xfer.Down {
				cancelled = "cancelled, nothing was changed"
			}
			if *asJSON {
				return 0, writeJSON(e.stdout, run.doc("cancelled", nil))
			}
			fmt.Fprintln(e.stdout, cancelled)
			return 0, nil
		}
	}

	if !*asJSON {
		fmt.Fprintln(e.stdout, startLine(plan, from, dir))
	}
	prog := newProgress(e.stdout, e.stderr, dir, plan, *asJSON)
	hooks := xfer.Hooks{OnBytes: prog.bytes, OnFile: prog.file, OnProblem: prog.problem, OnText: prog.text}

	var res xfer.Result
	if dir == xfer.Up {
		res, err = xfer.Upload(ctx, rem, p.root, plan, hooks)
	} else {
		res, err = xfer.Download(ctx, rem, p.root, plan, hooks)
	}
	prog.finish()
	if err != nil {
		return 1, err
	}
	if res.RootGone {
		if dir == xfer.Up {
			return 1, fmt.Errorf(`cannot use the remote folder %s: it cannot be created or you have no access (check "remotePath" in %s)`, desc, p.cfg.RelFile())
		}
		return 1, fmt.Errorf("cannot read %s (it does not exist or you have no access)", desc)
	}

	updateState(p.root, man, plan, res, *force, e.stderr)
	return e.finishSync(run, res, desc)
}

func (e *env) finishSync(run *syncRun, res xfer.Result, desc string) (int, error) {
	var failures []xfer.Failure
	for _, f := range res.Failed {
		if f.Kind != "note" {
			failures = append(failures, f)
		}
	}
	toSend := len(run.plan.Send)
	total := toSend + len(run.plan.Warn)
	sent := len(res.Sent)
	status := "done"
	code := 0
	var resultErr error

	switch {
	case res.Interrupted:
		status, code = "failed", 1
		resultErr = fmt.Errorf("interrupted: %d of %d file(s) were confirmed before the stop", sent, toSend)
	case res.Lost:
		status, code = "failed", 1
		resultErr = lostError(res, sent, toSend, run.dir, desc)
	case len(failures) > 0:
		status, code = "failed", 1
		if !run.asJSON {
			head := fmt.Sprintf("failed: %s %d of %d file(s) arrived (%s)", verbOf(run.dir), sent, total, humanSize(sumSizes(res.Sent)))
			if total > sent {
				head += fmt.Sprintf("; %d did not", total-sent)
			}
			if other := otherFailures(run.plan, failures); other > 0 {
				head += fmt.Sprintf("; %d other problem(s)", other)
			}
			fmt.Fprintln(e.stderr, head+":")
			for i, f := range failures {
				if i == 20 {
					fmt.Fprintf(e.stderr, "  ... and %d more\n", len(failures)-20)
					break
				}
				fmt.Fprintf(e.stderr, "  %s   %s\n", f.Path, failReason(f))
			}
		}
		resultErr = fmt.Errorf("%s failed; fix the cause and run the same command again (files that arrived are not sent twice)", nFiles(len(failures)))
	}

	if run.asJSON {
		if err := writeJSON(e.stdout, run.doc(status, &res)); err != nil {
			return 1, err
		}
		return code, resultErr
	}
	if status == "done" {
		fmt.Fprintln(e.stdout, doneLine(run.dir, res))
	}
	return code, resultErr
}

// otherFailures counts failures that are not a planned file: a delete or a folder that failed.
func otherFailures(plan xfer.Plan, failures []xfer.Failure) int {
	planned := map[string]bool{}
	for _, it := range plan.Send {
		planned[it.Path] = true
	}
	for _, w := range plan.Warn {
		planned[w.Path] = true
	}
	n := 0
	for _, f := range failures {
		if !planned[f.Path] {
			n++
		}
	}
	return n
}

// failReason is f.Line without the "! KIND <path>" lead, so the list shows the path only once.
func failReason(f xfer.Failure) string {
	s := strings.TrimPrefix(f.Line, "! ")
	for _, lead := range []string{"invalid name", "link in path"} {
		if rest, ok := strings.CutPrefix(s, lead+": "+f.Path); ok && (rest == "" || rest[0] == ' ') {
			return lead + rest
		}
	}
	kind, rest, ok := strings.Cut(s, " "+f.Path+"  ")
	if !ok || strings.Contains(kind, " ") {
		return s
	}
	if kind == "PERMISSION" && strings.HasPrefix(rest, "owner ") {
		return "not writable on the server, " + rest
	}
	return rest
}

func lostError(res xfer.Result, sent, total int, dir xfer.Direction, desc string) error {
	what := "connection lost"
	switch {
	case res.ExitCode == 4:
		what = "the server script rejected the request"
		if len(res.ServerText) > 0 {
			what += ": " + res.ServerText[0]
		}
	case res.ExitCode != 255 && res.ExitCode != -1:
		what = "the server script ended early"
		if len(res.ServerText) > 0 {
			what += ": " + res.ServerText[0]
		}
	}
	return fmt.Errorf(`%s after %d of %d file(s) were confirmed by the server; the rest is unknown: run "sftpx diff" to see what is still missing`, what, sent, total)
}

func doneLine(dir xfer.Direction, res xfer.Result) string {
	verb := "upload"
	if dir == xfer.Down {
		verb = "download"
	}
	extra := ""
	if len(res.Deleted) > 0 {
		extra = fmt.Sprintf(", deleted %s", nFiles(len(res.Deleted)))
	}
	return fmt.Sprintf("done: %s %s, %s%s in %s", verb, nFiles(len(res.Sent)),
		humanSize(sumSizes(res.Sent)), extra, formatDuration(res.Elapsed))
}

func nFiles(n int) string {
	return fmt.Sprintf("%d file(s)", n)
}

// updateState writes the manifest for what arrived and was verified, and clears -f conflicts that arrived.
func updateState(root string, man *state.Manifest, plan xfer.Plan, res xfer.Result, force bool, stderr io.Writer) {
	var arrived []string
	for _, d := range res.Sent {
		man.Set(d.Path, state.Rec{Size: d.Size, Mtime: d.Mtime})
		arrived = append(arrived, d.Path)
	}
	for _, path := range res.Deleted {
		man.Delete(path)
	}
	for _, it := range plan.SameItems {
		man.Set(it.Path, state.Rec{Size: it.Size, Mtime: it.Mtime})
	}
	if err := man.Save(root); err != nil {
		fmt.Fprintf(stderr, "note: cannot write .sftpx/manifest: %v\n", err)
	}
	if force && len(arrived) > 0 {
		if err := state.ClearConflicts(root, arrived); err != nil {
			fmt.Fprintf(stderr, "note: cannot update .sftpx/conflicts: %v\n", err)
		}
	}
}

func (e *env) syncListing(p *project, rem transport.Remote, dir xfer.Direction, scopes []string, withListing bool) (scan.Listing, error) {
	if dir == xfer.Down {
		return p.fetchRemote(rem)
	}
	var out bytes.Buffer
	if err := rem.Run(context.Background(), transport.SyncListScript(rem.Path(), scopes, withListing), nil, &out, io.Discard); err != nil {
		return scan.Listing{}, err
	}
	return scan.ParseRemote(out.Bytes(), p.matcher)
}

func (p *project) checkMatches(args, scopes []string, local []scan.Entry, l scan.Listing) error {
	for i, s := range scopes {
		if s == "." {
			continue
		}
		if !anyIn(local, s) && !anyIn(l.Entries, s) {
			return fmt.Errorf("no file matches: %s (check the spelling, or the \"ignore\" list in %s)", args[i], p.cfg.RelFile())
		}
	}
	return nil
}

func anyIn(entries []scan.Entry, s string) bool {
	for _, e := range entries {
		if xfer.InScope(e.Path, []string{s}) {
			return true
		}
	}
	return false
}

func countFiles(entries []scan.Entry, scopes []string) int {
	n := 0
	for _, e := range entries {
		if e.Type == 'f' && xfer.InScope(e.Path, scopes) {
			n++
		}
	}
	return n
}

func scopeText(args []string) string {
	if len(args) == 0 {
		return "the project"
	}
	return strings.Join(args, " ")
}

func sumSizes(items []xfer.Done) int64 {
	var n int64
	for _, it := range items {
		n += it.Size
	}
	return n
}

func sumItems(items []xfer.Item) int64 {
	var n int64
	for _, it := range items {
		n += it.Size
	}
	return n
}

func summaryOf(plan xfer.Plan) string {
	s := fmt.Sprintf("%s, %s", nFiles(len(plan.Send)), humanSize(sumItems(plan.Send)))
	if len(plan.Delete) > 0 {
		s += fmt.Sprintf(" and delete %s", nFiles(len(plan.Delete)))
	}
	return s
}

func startLine(plan xfer.Plan, desc string, dir xfer.Direction) string {
	verb, route := "upload", fmt.Sprintf("local -> %s", desc)
	if dir == xfer.Down {
		verb, route = "download", fmt.Sprintf("%s -> local", desc)
	}
	text := fmt.Sprintf("starting: %s %s, %s", verb, nFiles(len(plan.Send)), humanSize(sumItems(plan.Send)))
	if len(plan.Delete) > 0 {
		text += fmt.Sprintf(", delete %s", nFiles(len(plan.Delete)))
	}
	if plan.Mode == "stream" {
		why := "the target is empty"
		if dir == xfer.Down {
			why = "the local folder is empty"
		}
		text += ", stream mode: " + why
	}
	return fmt.Sprintf("%s  (%s)", text, route)
}

// question is the y/N text of 9.4.
func question(plan xfer.Plan, desc string, dir xfer.Direction, all bool) string {
	files := nFiles(len(plan.Send))
	size := humanSize(sumItems(plan.Send))
	if dir == xfer.Up {
		switch {
		case all:
			return fmt.Sprintf("OVERWRITE everything: send %s, %s to %s; files that are newer there will be replaced. Continue? [y/N] ", files, size, desc)
		case len(plan.Delete) > 0:
			return fmt.Sprintf("send %s, %s and DELETE %s on %s? [y/N] ", files, size, nFiles(len(plan.Delete)), desc)
		}
		return fmt.Sprintf("send %s, %s to %s? [y/N] ", files, size, desc)
	}
	switch {
	case all:
		return fmt.Sprintf("OVERWRITE everything: get %s, %s from %s; local files that are newer will be replaced. Continue? [y/N] ", files, size, desc)
	case len(plan.Delete) > 0:
		return fmt.Sprintf("get %s, %s and DELETE %d local file(s)? [y/N] ", files, size, len(plan.Delete))
	}
	return fmt.Sprintf("get %s, %s from %s? [y/N] ", files, size, desc)
}

const (
	planSendRows   = 50
	planSkipRows   = 50
	planDeleteRows = 20
)

func printPlan(w io.Writer, plan xfer.Plan, desc string, dir xfer.Direction, all bool) {
	stream := !all && plan.Mode == "stream"
	how := "--all, overwrites everything"
	switch {
	case stream:
		how = fmt.Sprintf("stream mode, %s", nFiles(len(plan.Send)+len(plan.Skip)+len(plan.Delete)+len(plan.Warn)))
	case !all:
		how = fmt.Sprintf("compare mode, %d file(s) differ", len(plan.Send)+len(plan.Skip)+len(plan.Delete)+len(plan.Warn))
	}
	if dir == xfer.Up {
		fmt.Fprintf(w, "plan: upload to %s (%s)\n", desc, how)
	} else {
		fmt.Fprintf(w, "plan: download from %s (%s)\n", desc, how)
	}
	if stream {
		fmt.Fprintln(w, "note: stream mode: nothing is there yet, everything is taken, nothing is compared")
	}
	var rows [][]string
	addRows := func(action string, items []xfer.Item, limit int, noun string) {
		for i, it := range items {
			if i == limit {
				rows = append(rows, []string{"...", "", fmt.Sprintf("and %d more %s rows (sftpx diff lists them all)", len(items)-limit, noun), ""})
				break
			}
			reason := it.Reason
			if action == "skip" {
				reason += " (use -f to overwrite)"
				if it.Reason == "conflict" {
					reason = "conflict: the file changed since the last sync (use -f)"
				}
			}
			rows = append(rows, []string{action, humanSize(it.Size), it.Path, reason})
		}
	}
	addRows("send", plan.Send, planSendRows, "send")
	addRows("skip", plan.Skip, planSkipRows, "skip")
	addRows("delete", plan.Delete, planDeleteRows, "delete")
	notWritable := 0
	for _, wn := range plan.Warn {
		rows = append(rows, []string{"warn", "-", wn.Path, wn.Text})
		if wn.Kind == "not writable" {
			notWritable++
		}
	}
	if len(rows) > 0 {
		renderTable(w, []string{"ACTION", "SIZE", "PATH", "REASON"}, rows, false)
	}
	summary := fmt.Sprintf("send %s %s, skip %d, delete %d", nFiles(len(plan.Send)), humanSize(sumItems(plan.Send)), len(plan.Skip), len(plan.Delete))
	if stream {
		summary = fmt.Sprintf("send %s, %s", nFiles(len(plan.Send)), humanSize(sumItems(plan.Send)))
	}
	if notWritable > 0 {
		summary += fmt.Sprintf(", not writable %d", notWritable)
	}
	if plan.Same > 0 {
		summary += fmt.Sprintf("; %d same", plan.Same)
	}
	fmt.Fprintln(w, summary)
}

type jsonSyncItem struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	Reason string `json:"reason"`
}

type jsonSyncWarn struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
	Text string `json:"text"`
}

type jsonSyncPlan struct {
	Send     []jsonSyncItem `json:"send"`
	Skip     []jsonSyncItem `json:"skip"`
	Delete   []jsonSyncItem `json:"delete"`
	Warnings []jsonSyncWarn `json:"warnings"`
	Same     int            `json:"same"`
}

type jsonSyncFail struct {
	Path   string `json:"path"`
	Kind   string `json:"kind"`
	Detail string `json:"detail"`
}

type jsonSyncNote struct {
	Path  string `json:"path"`
	What  string `json:"what"`
	Owner string `json:"owner"`
}

type jsonSyncResult struct {
	Sent    int            `json:"sent"`
	Bytes   int64          `json:"bytes"`
	Deleted int            `json:"deleted"`
	Seconds float64        `json:"seconds"`
	Failed  []jsonSyncFail `json:"failed"`
	Notes   []jsonSyncNote `json:"notes"`
}

type jsonSyncDoc struct {
	Command    string          `json:"command"`
	Status     string          `json:"status"`
	Mode       string          `json:"mode"`
	DryRun     bool            `json:"dryRun"`
	Project    string          `json:"project"`
	Remote     string          `json:"remote"`
	RemoteUser string          `json:"remoteUser"`
	Plan       *jsonSyncPlan   `json:"plan"`
	Result     *jsonSyncResult `json:"result"`
	Created    bool            `json:"created,omitempty"`
}

// doc builds the --json document. res is nil unless a transfer ran.
func (r *syncRun) doc(status string, res *xfer.Result) jsonSyncDoc {
	d := jsonSyncDoc{Command: string(r.dir), Status: status, Mode: r.plan.Mode, DryRun: r.dry,
		Project: r.proj.cfg.Name, Remote: r.rem.Describe(), RemoteUser: r.listing.User}
	if r.plan.Mode == "compare" {
		d.Plan = &jsonSyncPlan{Send: []jsonSyncItem{}, Skip: []jsonSyncItem{}, Delete: []jsonSyncItem{}, Warnings: []jsonSyncWarn{}, Same: r.plan.Same}
		for _, it := range r.plan.Send {
			d.Plan.Send = append(d.Plan.Send, jsonSyncItem{Path: it.Path, Size: it.Size, Reason: it.Reason})
		}
		for _, it := range r.plan.Skip {
			d.Plan.Skip = append(d.Plan.Skip, jsonSyncItem{Path: it.Path, Size: it.Size, Reason: it.Reason})
		}
		for _, it := range r.plan.Delete {
			d.Plan.Delete = append(d.Plan.Delete, jsonSyncItem{Path: it.Path, Size: it.Size, Reason: it.Reason})
		}
		for _, w := range r.plan.Warn {
			d.Plan.Warnings = append(d.Plan.Warnings, jsonSyncWarn{Path: w.Path, Kind: w.Kind, Text: w.Text})
		}
	}
	if res != nil {
		out := &jsonSyncResult{Sent: len(res.Sent), Bytes: res.Bytes, Deleted: len(res.Deleted),
			Seconds: res.Elapsed.Seconds(), Failed: []jsonSyncFail{}, Notes: []jsonSyncNote{}}
		for _, f := range res.Failed {
			if f.Kind == "note" {
				continue
			}
			out.Failed = append(out.Failed, jsonSyncFail{Path: f.Path, Kind: jsonKind(f.Kind), Detail: strings.TrimPrefix(f.Line, "! ")})
		}
		for _, n := range res.Notes {
			out.Notes = append(out.Notes, jsonSyncNote{Path: n.Path, What: n.What, Owner: n.Owner})
		}
		d.Result = out
	}
	return d
}

func jsonKind(kind string) string {
	switch kind {
	case "case-clash":
		return "invalid-name"
	case "":
		return "server"
	}
	return kind
}

func formatDuration(d time.Duration) string {
	switch {
	case d < time.Second:
		return "<1 s"
	case d < time.Minute:
		return fmt.Sprintf("%d s", int(math.Round(d.Seconds())))
	}
	whole := int(math.Round(d.Seconds()))
	return fmt.Sprintf("%d min %d s", whole/60, whole%60)
}

func verbOf(dir xfer.Direction) string {
	if dir == xfer.Down {
		return "download"
	}
	return "upload"
}
