package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"sftpx/internal/proj"
	"sftpx/internal/state"
	"sftpx/internal/xfer"
)

const (
	waitDefaultSec   = 120
	waitPoll         = 100 * time.Millisecond
	waitStallLimit   = 45 * time.Second
	waitConnGrace    = 15 * time.Second
	waitSilentLimit  = 30 * time.Second
	waitProgressEach = 10 * time.Second
	waitListMax      = 5
)

// waitResult is what `wait --json` prints (7.6).
type waitResult struct {
	Project     string               `json:"project"`
	OK          bool                 `json:"ok"`
	Reason      string               `json:"reason"`
	Message     string               `json:"message"`
	Watch       string               `json:"watch"`
	OneShot     bool                 `json:"oneShot"`
	WaitedMs    int64                `json:"waitedMs"`
	TimeoutSec  int                  `json:"timeoutSec"`
	SentFiles   int                  `json:"sentFiles"`
	Pending     int                  `json:"pending"`
	HeldDeletes int                  `json:"heldDeletes"`
	Conflicts   []string             `json:"conflicts"`
	Problems    []state.WatchProblem `json:"problems"`
}

// waitView is what waitStep sees at one poll: the state file, whether it could be read, and the clocks.
type waitView struct {
	ws          state.WatchState
	readOK      bool
	acked       bool
	stalledFor  time.Duration // since the phase (or the state file) last changed
	reconnFor   time.Duration // since the connection went "reconnecting"
	sinceUpdate time.Duration // since the watch last wrote its state
	elapsed     time.Duration
	timeout     time.Duration
}

// waitStep decides one poll of a running watch (7.6 A, table rows 2 to 11, in the table's order). It returns
// done=false to keep waiting.
func waitStep(v waitView) (done bool, reason string) {
	ws := v.ws
	reconnecting := ws.Connection == "reconnecting"
	switch {
	case !v.readOK || ws.Phase != "":
		if v.stalledFor >= waitStallLimit {
			return true, "not_responding"
		}
	case ws.HeldDeletes > 0:
		return true, "held_deletes"
	case v.sinceUpdate > waitSilentLimit:
		return true, "not_responding"
	case reconnecting && v.reconnFor >= waitConnGrace:
		return true, "connection_lost"
	}
	if !v.acked {
		if v.elapsed >= v.timeout {
			return true, timeoutReason(reconnecting)
		}
		return false, ""
	}
	switch {
	case ws.Conflicts > 0:
		return true, "conflict"
	case hasProblem(ws, "permission"):
		return true, "permission"
	case hasProblem(ws, "server"):
		return true, "server_error"
	case ws.Idle && ws.Pending == 0:
		return true, ""
	}
	if v.elapsed >= v.timeout {
		return true, timeoutReason(reconnecting)
	}
	return false, ""
}

// timeoutReason: a timeout while the connection is down is reported as the connection's loss.
func timeoutReason(reconnecting bool) string {
	if reconnecting {
		return "connection_lost"
	}
	return "timeout"
}

func hasProblem(ws state.WatchState, kind string) bool {
	for _, p := range ws.Problems {
		if p.Kind == kind {
			return true
		}
	}
	return false
}

// waitExit maps a wait result to the exit code (SPEC 5 and 16.1). Part 4 question Q1 asks for separate codes; this
// function is the one place that changes when the owner answers.
func waitExit(reason string) int {
	if reason == "" {
		return 0
	}
	return 1
}

func (e *env) cmdWait(args []string) (int, error) {
	fs := newFlags("wait")
	timeout := fs.Int("timeout", waitDefaultSec, "")
	asJSON := fs.Bool("json", false, "")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return e.argErr("wait", fs, args, err)
	}
	if len(pos) > 0 {
		return 2, errors.New("wait takes no path (see: sftpx wait --help)")
	}
	if *timeout < 1 {
		return 2, errors.New("--timeout needs a whole number of seconds, 1 or more")
	}
	p, err := loadProject()
	if err != nil {
		return 2, err
	}
	res := waitResult{Project: p.cfg.Name, Conflicts: []string{}, Problems: []state.WatchProblem{}, TimeoutSec: *timeout, Watch: "running"}
	if res.Project == "" {
		res.Project = p.root
	}
	started := time.Now()
	timeoutDur := time.Duration(*timeout) * time.Second
	if proj.LockedBy(p.root) == 0 {
		return e.waitOneShot(p, res, *asJSON, started, timeoutDur)
	}
	return e.waitWatch(p, res, *asJSON, started)
}

// waitWatch is 7.6 A: ask the running watch to flush, then wait for its acknowledgement and the decision.
func (e *env) waitWatch(p *project, res waitResult, asJSON bool, started time.Time) (int, error) {
	root := p.root
	id, err := state.RequestFlush(root, os.Getpid(), started)
	if err != nil {
		return 1, fmt.Errorf("cannot ask the watch to flush: %v", err)
	}
	defer state.ClearFlush(root, id)
	timeout := time.Duration(res.TimeoutSec) * time.Second
	var before state.WatchState
	if ws, err := state.ReadWatchState(root); err == nil {
		before = ws
	}
	lastKey := ""
	lastChange := started
	if fi, err := os.Stat(state.LockPath(root, "pid")); err == nil && fi.ModTime().After(started) {
		lastChange = fi.ModTime()
	}
	lastUpdate := started
	reconnSince := time.Time{}
	nextProgress := 2 * time.Second
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigs)
	for {
		now := time.Now()
		if proj.LockedBy(root) == 0 {
			state.ClearFlush(root, id)
			fmt.Fprintln(e.stderr, "the watch stopped; sending the changes once")
			return e.waitOneShot(p, res, asJSON, started, timeout)
		}
		ws, rerr := state.ReadWatchState(root)
		readOK := rerr == nil
		key := "unreadable"
		if readOK {
			key = fmt.Sprintf("%s/%d", ws.Phase, ws.PhaseN)
			if t, err := time.Parse(time.RFC3339, ws.Updated); err == nil {
				lastUpdate = t
			}
		}
		if key != lastKey {
			if lastKey != "" {
				lastChange = now
			}
			lastKey = key
		}
		if readOK && ws.Connection == "reconnecting" {
			if reconnSince.IsZero() {
				reconnSince = now
			}
		} else {
			reconnSince = time.Time{}
		}
		acked := readOK && containsString(ws.Flushed, id)
		view := waitView{ws: ws, readOK: readOK, acked: acked, stalledFor: now.Sub(lastChange),
			sinceUpdate: now.Sub(lastUpdate), elapsed: now.Sub(started), timeout: timeout}
		if !reconnSince.IsZero() {
			view.reconnFor = now.Sub(reconnSince)
		}
		done, reason := waitStep(view)
		if done {
			return e.finishWait(root, res, ws, before, reason, started, asJSON)
		}
		if view.elapsed >= nextProgress {
			e.waitProgress(ws, view.elapsed)
			nextProgress += waitProgressEach
		}
		select {
		case <-sigs:
			state.ClearFlush(root, id)
			return e.finishWait(root, res, ws, before, "interrupted", started, asJSON)
		case <-time.After(waitPoll):
		}
	}
}

func (e *env) waitProgress(ws state.WatchState, elapsed time.Duration) {
	fmt.Fprintln(e.stderr, waitProgressText(ws, elapsed))
}

func waitProgressText(ws state.WatchState, elapsed time.Duration) string {
	secs := int(elapsed / time.Second)
	switch {
	case ws.Phase != "":
		return fmt.Sprintf("waiting: the watch is still starting (%s) (%d s) ...", ws.Phase, secs)
	case ws.Pending == 0:
		return fmt.Sprintf("waiting for the watch to confirm the sync (%d s) ...", secs)
	}
	return fmt.Sprintf("waiting: %d change(s) not yet on the server (%d s) ...", ws.Pending, secs)
}

// finishWait turns the decision into the result and prints it (human lines to stderr in --json mode).
func (e *env) finishWait(root string, res waitResult, ws state.WatchState, before state.WatchState, reason string, started time.Time, asJSON bool) (int, error) {
	res.WaitedMs = time.Since(started).Milliseconds()
	res.Pending = ws.Pending
	res.HeldDeletes = ws.HeldDeletes
	res.Conflicts = append([]string{}, state.ListConflicts(root)...)
	res.Problems = append([]state.WatchProblem{}, ws.Problems...)
	res.SentFiles = max(0, ws.SentFiles-before.SentFiles)
	res.Reason = reason
	res.OK = reason == ""
	res.Message = waitText(reason, res, ws, root)
	return e.emitWait(res, asJSON)
}

func (e *env) emitWait(res waitResult, asJSON bool) (int, error) {
	code := waitExit(res.Reason)
	if asJSON {
		if err := writeJSON(e.stdout, res); err != nil {
			return 1, err
		}
		fmt.Fprintln(e.stderr, res.Message)
		return code, nil
	}
	if res.OK {
		fmt.Fprintln(e.stdout, res.Message)
	} else {
		fmt.Fprintln(e.stderr, res.Message)
	}
	return code, nil
}

// waitText is the one line of a wait result (7.6 table). The first words are fixed: tests and agents rely on them.
func waitText(reason string, res waitResult, ws state.WatchState, root string) string {
	switch reason {
	case "":
		if res.SentFiles > 0 {
			return fmt.Sprintf("synced: %d file(s) sent, nothing pending", res.SentFiles)
		}
		return "synced: nothing pending"
	case "conflict":
		return fmt.Sprintf("cannot sync: %d file(s) in conflict (the server changed since the last sync): %s; see: sftpx diff \"%s\"; then sftpx up -f <path> (local wins) or sftpx down -f <path> (server wins)",
			len(res.Conflicts), listPaths(res.Conflicts), res.Conflicts[0])
	case "permission":
		p := firstProblem(ws, "permission")
		return fmt.Sprintf("cannot sync: no permission on the server for %s (%s); see: sftpx status", p.Path, p.Text)
	case "server_error":
		var paths []string
		for _, p := range ws.Problems {
			if p.Kind == "server" {
				paths = append(paths, p.Path)
			}
		}
		return fmt.Sprintf("cannot sync: the server refused %d file(s): %s (%s); see: sftpx status", len(paths), listPaths(paths), firstProblem(ws, "server").Text)
	case "held_deletes":
		return fmt.Sprintf("cannot sync: %d delete(s) wait for an answer (the Yes/No window, or: sftpx up --delete); see: sftpx status", ws.HeldDeletes)
	case "connection_lost":
		return fmt.Sprintf("cannot sync: the connection to %s is lost (%s); the watch keeps trying; see: sftpx log", res.Project, ws.ConnectionNote)
	case "not_responding":
		if ws.Phase != "" {
			return fmt.Sprintf("cannot sync: the watch (pid %d) is still starting and made no progress for %d s (phase %q); see: sftpx log; restart: sftpx stop && sftpx start",
				ws.PID, int(waitStallLimit/time.Second), ws.Phase)
		}
		return fmt.Sprintf("cannot sync: the watch (pid %d) has not written its state for a long time; see: sftpx log; restart: sftpx stop && sftpx start", ws.PID)
	case "interrupted":
		return "interrupted: the watch keeps sending the changes; see: sftpx status"
	case "timeout":
		if ws.Phase != "" {
			return fmt.Sprintf("timed out after %d s: the watch is still starting (phase %q, %d done)", res.TimeoutSec, ws.Phase, ws.PhaseN)
		}
		return fmt.Sprintf("timed out after %d s: %d change(s) are still not on the server (watch pid %d); see: sftpx status", res.TimeoutSec, ws.Pending, ws.PID)
	}
	return "cannot sync: " + reason
}

func firstProblem(ws state.WatchState, kind string) state.WatchProblem {
	for _, p := range ws.Problems {
		if p.Kind == kind {
			return p
		}
	}
	return state.WatchProblem{}
}

// listPaths joins at most 5 paths, then "... and N more".
func listPaths(paths []string) string {
	if len(paths) <= waitListMax {
		return strings.Join(paths, ", ")
	}
	return fmt.Sprintf("%s, ... and %d more", strings.Join(paths[:waitListMax], ", "), len(paths)-waitListMax)
}

// waitOneShot is 7.6 B: no watch runs, so one `up -y` sends the changes itself (SPEC 16.1). The plan of that upload
// decides: files it skipped (newer on the server or in conflict) are not reported as synced, and --timeout limits it.
func (e *env) waitOneShot(p *project, res waitResult, asJSON bool, started time.Time, timeout time.Duration) (int, error) {
	res.Watch = "not running"
	res.OneShot = true
	fmt.Fprintf(e.stderr, "no watch is running for %s: sending the changes once (like: sftpx up -y)\n", res.Project)
	base, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(base, timeout)
	defer cancel()
	var buf bytes.Buffer
	sub := &env{stdin: e.stdin, stdout: &buf, stderr: e.stderr}
	code, err := sub.cmdSyncCtx(ctx, xfer.Up, []string{"-y", "--json"})
	res.WaitedMs = time.Since(started).Milliseconds()
	if code == 2 {
		return 2, err
	}
	var doc jsonSyncDoc
	docErr := json.Unmarshal(buf.Bytes(), &doc)
	v := oneShotOutcome(doc, docErr, code, err, ctx.Err(), res.TimeoutSec)
	res.Reason = v.reason
	res.Message = v.message
	res.OK = v.reason == ""
	res.SentFiles = v.sent
	res.Problems = append(res.Problems, v.problems...)
	if len(v.conflicts) > 0 {
		res.Conflicts = v.conflicts
	}
	return e.emitWait(res, asJSON)
}

// oneShotVerdict is what the one-shot upload reports: an empty reason means synced.
type oneShotVerdict struct {
	reason    string
	message   string
	problems  []state.WatchProblem
	conflicts []string
	sent      int
}

// oneShotOutcome judges the one-shot upload (7.6 B). The order is part of the rule: a deadline wins over whatever
// the upload printed, and a failed file wins over a skipped one.
func oneShotOutcome(doc jsonSyncDoc, docErr error, code int, err error, ctxErr error, timeoutSec int) oneShotVerdict {
	switch {
	case errors.Is(ctxErr, context.DeadlineExceeded):
		return oneShotVerdict{reason: "timeout",
			message: fmt.Sprintf("timed out after %d s while sending the changes once; see: sftpx status", timeoutSec)}
	case docErr == nil && doc.Result != nil && len(doc.Result.Failed) > 0:
		f := doc.Result.Failed[0]
		var problems []state.WatchProblem
		for _, x := range doc.Result.Failed {
			problems = append(problems, state.WatchProblem{Path: x.Path, Kind: x.Kind, Text: x.Detail})
		}
		if f.Kind == "permission" {
			return oneShotVerdict{reason: "permission", problems: problems,
				message: fmt.Sprintf("cannot sync: no permission on the server for %s (%s); see: sftpx status", f.Path, f.Detail)}
		}
		return oneShotVerdict{reason: "server_error", problems: problems,
			message: fmt.Sprintf("cannot sync: the server refused %d file(s): %s (%s); see: sftpx status", len(doc.Result.Failed), f.Path, f.Detail)}
	case docErr == nil && doc.Plan != nil && len(doc.Plan.Skip) > 0:
		var paths []string
		for _, it := range doc.Plan.Skip {
			paths = append(paths, it.Path)
		}
		return oneShotVerdict{reason: "newer_on_server", conflicts: paths,
			message: fmt.Sprintf("cannot sync: %d file(s) are newer on the server or in conflict and were not sent: %s; see: sftpx diff; sftpx up -f (local wins) or sftpx down (server wins)",
				len(paths), listPaths(paths))}
	case err != nil || code != 0:
		detail := "see: sftpx status"
		if err != nil {
			detail = err.Error()
		}
		return oneShotVerdict{reason: "upload_failed", message: "cannot sync: the upload failed: " + detail}
	case docErr != nil:
		return oneShotVerdict{reason: "upload_failed", message: "cannot sync: the upload did not report its result; see: sftpx status"}
	}
	if doc.Result != nil && doc.Result.Sent > 0 {
		return oneShotVerdict{sent: doc.Result.Sent,
			message: fmt.Sprintf("synced: no watch is running; %d file(s) sent once", doc.Result.Sent)}
	}
	return oneShotVerdict{message: "synced: no watch is running; all files are already on the server"}
}

func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
