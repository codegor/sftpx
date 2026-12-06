package proj

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"sftpx/internal/config"
	"sftpx/internal/state"
)

const (
	startStall     = 45 * time.Second
	startKillAfter = 5 * time.Second
	startMax       = 10 * time.Minute
	startPoll      = 100 * time.Millisecond
	backgroundEnv  = "SFTPX_BACKGROUND=1"
)

// StartOptions: Exe is the sftpx program to run as "watch"; Progress gets the stderr lines of a slow start. Stall must
// be the same limit the watch uses for its own watchdog (SFTPX_TEST_START_STALL_MS shortens both).
type StartOptions struct {
	Exe       string
	Progress  func(text string)
	Stall     time.Duration
	KillAfter time.Duration
	Max       time.Duration
	Poll      time.Duration
	Name      string
	Host      string
}

// StartResult: the watch that is running (Already is true when one was running before the call).
type StartResult struct {
	PID     int
	Already bool
	Note    string
	State   state.WatchState
}

// StartError is a failed start; its text is the one line the user reads.
type StartError struct {
	Msg string
	// Still is true when the watch is alive and still starting after startMax: it is not a failure of the watch.
	Still bool
}

func (e *StartError) Error() string { return e.Msg }

// StartErrPath is the file in which a background watch writes its startup error (read by Start).
func StartErrPath(root string) string {
	return filepath.Join(root, ".sftpx", "start.err")
}

// WriteStartErr records why a background watch could not start: one line, control characters replaced.
func WriteStartErr(root string, err error) {
	text := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return '?'
		}
		return r
	}, err.Error())
	os.MkdirAll(filepath.Join(root, ".sftpx"), 0o755)
	os.WriteFile(StartErrPath(root), []byte(text+"\n"), 0o644)
}

// Start runs the watch of t in the background and returns when it really runs, or says why not (section 7.1.2).
func Start(t Target, o StartOptions) (StartResult, error) {
	root := t.Root
	if pid := LockedBy(root); pid != 0 {
		return StartResult{PID: pid, Already: true}, nil
	}
	if err := os.MkdirAll(filepath.Join(root, ".sftpx"), 0o755); err != nil {
		return StartResult{}, err
	}
	if err := config.EnsureGitignore(root); err != nil {
		return StartResult{}, err
	}
	os.Remove(StartErrPath(root))

	child, note, err := spawnWatch(root, o)
	if err != nil {
		return StartResult{}, &StartError{Msg: fmt.Sprintf("cannot start the watch: %v", err)}
	}
	res, err := awaitStart(root, child, o)
	if err == nil {
		res.Note = note
	}
	return res, err
}

// startedChild is the spawned watch as awaitStart sees it; the tests give a fake.
type startedChild struct {
	pid    int
	exited <-chan struct{}
	code   func() int
	kill   func() error
}

// spawnWatch starts "sftpx watch" detached. On Windows a job that forbids breakaway refuses the flag; then it is
// started once more without it, and the note says so.
func spawnWatch(root string, o StartOptions) (startedChild, string, error) {
	note := ""
	devnull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return startedChild{}, "", err
	}
	defer devnull.Close()
	cmd := newWatchCmd(o.Exe, root, devnull, true)
	err = cmd.Start()
	if err != nil && errors.Is(err, fs.ErrPermission) {
		cmd = newWatchCmd(o.Exe, root, devnull, false)
		err = cmd.Start()
		note = "note: your terminal may stop this watch when it closes (its job does not allow breakaway)"
	}
	if err != nil {
		return startedChild{}, "", err
	}
	exited := make(chan struct{})
	code := -1
	go func() {
		cmd.Wait()
		if cmd.ProcessState != nil {
			code = cmd.ProcessState.ExitCode()
		}
		close(exited)
	}()
	pid := cmd.Process.Pid
	return startedChild{pid: pid, exited: exited, code: func() int { return code },
		kill: func() error { return killAndCheck(pid) }}, note, nil
}

func newWatchCmd(exe, root string, devnull *os.File, breakaway bool) *exec.Cmd {
	cmd := exec.Command(exe, "watch")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), backgroundEnv)
	cmd.Stdin = devnull
	cmd.Stdout = devnull
	cmd.Stderr = devnull
	cmd.SysProcAttr = detachedAttr(breakaway)
	return cmd
}

// awaitStart judges progress, not a total time (7.1.2). The watch ends itself after o.Stall without progress; start
// kills it only when it is still there o.KillAfter later.
func awaitStart(root string, child startedChild, o StartOptions) (StartResult, error) {
	stall := o.Stall
	if stall == 0 {
		stall = startStall
	}
	killAfter := o.KillAfter
	if killAfter == 0 {
		killAfter = startKillAfter
	}
	limit := o.Max
	if limit == 0 {
		limit = startMax
	}
	poll := o.Poll
	if poll == 0 {
		poll = startPoll
	}
	began := time.Now()
	lastKey, lastChange := "", began
	nextNote := time.Second
	var ws state.WatchState
	seen := false
	for {
		select {
		case <-child.exited:
			if pid := lostRaceTo(root, child.pid, poll); pid != 0 {
				return StartResult{PID: pid, Already: true}, nil
			}
			return StartResult{}, &StartError{Msg: startFailure(root, child.code())}
		default:
		}
		if cur, err := state.ReadWatchState(root); err == nil && cur.PID == child.pid {
			ws, seen = cur, true
			key := fmt.Sprintf("%s/%d", ws.Phase, ws.PhaseN)
			if key != lastKey {
				lastKey, lastChange = key, time.Now()
			}
			if ws.Phase == "" && ws.Connection == "connected" {
				return StartResult{PID: child.pid, State: ws}, nil
			}
		}
		elapsed := time.Since(began)
		if o.Progress != nil && elapsed >= nextNote {
			o.Progress(progressText(o, ws, elapsed))
			nextNote += 10 * time.Second
		}
		if time.Since(lastChange) >= stall+killAfter {
			msg := stallText(stall, ws, seen)
			if err := child.kill(); err != nil {
				msg += "; " + err.Error()
			} else {
				msg += "; it was stopped; check the connection: ssh " + o.Host
			}
			select {
			case <-child.exited:
			case <-time.After(3 * time.Second):
			}
			removeDeadLock(root, child.pid)
			return StartResult{}, &StartError{Msg: msg}
		}
		if elapsed >= limit {
			return StartResult{}, &StartError{Still: true, Msg: fmt.Sprintf("%s is still starting after %s (phase %q, %d done); it keeps running; watch it with: sftpx ps",
				o.Name, DurationWords(limit), ws.Phase, ws.PhaseN)}
		}
		time.Sleep(poll)
	}
}

// lostRaceTo is the pid of another live watch that holds the lock after our child ended (two starts at once:
// the loser's child ends with "already running"). The winner may still be writing its pid file, so a lock folder
// without a readable pid is read again for a moment.
func lostRaceTo(root string, ours int, poll time.Duration) int {
	deadline := time.Now().Add(2 * time.Second)
	for {
		if pid := LockedBy(root); pid != 0 && pid != ours {
			return pid
		}
		if _, err := os.Stat(state.LockPath(root, "")); err != nil || time.Now().After(deadline) {
			return 0
		}
		time.Sleep(poll)
	}
}

func stallText(stall time.Duration, ws state.WatchState, seen bool) string {
	if !seen {
		return fmt.Sprintf("no progress for %s (the watch wrote no state)", DurationWords(stall))
	}
	return fmt.Sprintf("no progress for %s in phase %q (%d done)", DurationWords(stall), ws.Phase, ws.PhaseN)
}

// DurationWords: "45 s", "10 min", or "1500 ms" in tests that shorten the limits.
func DurationWords(d time.Duration) string {
	switch {
	case d%time.Minute == 0:
		return fmt.Sprintf("%d min", d/time.Minute)
	case d%time.Second == 0:
		return fmt.Sprintf("%d s", d/time.Second)
	}
	return fmt.Sprintf("%d ms", d/time.Millisecond)
}

// startFailure is the text of a watch that ended before it ran: its own message, or the exit code.
func startFailure(root string, code int) string {
	data, err := os.ReadFile(StartErrPath(root))
	if err == nil && strings.TrimSpace(string(data)) != "" {
		return strings.TrimSpace(string(data))
	}
	return fmt.Sprintf("the process ended with exit code %d and no message; check the folder's permissions (.sftpx)", code)
}

var phaseWords = map[string]string{
	"connecting": "connecting",
	"probe":      "checking file events",
	"scan":       "scanning local files",
	"list":       "scanning the server",
	"fetch":      "receiving the server list",
	"compare":    "comparing",
}

func progressText(o StartOptions, ws state.WatchState, elapsed time.Duration) string {
	word := phaseWords[ws.Phase]
	if word == "" || word == "connecting" {
		word = "connecting to " + o.Host
	}
	if elapsed < 2*time.Second {
		return fmt.Sprintf("starting %s (%s) ...", o.Name, word)
	}
	if ws.PhaseN > 0 {
		return fmt.Sprintf("still starting: %s (%d so far) ...", word, ws.PhaseN)
	}
	return fmt.Sprintf("still starting: %s ...", word)
}
