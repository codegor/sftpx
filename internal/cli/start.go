package cli

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"

	"sftpx/internal/config"
	"sftpx/internal/proj"
	"sftpx/internal/registry"
	"sftpx/internal/transport"
)

func (e *env) cmdStart(args []string) (int, error) {
	fs := newFlags("start")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return e.argErr("start", fs, args, err)
	}
	if len(pos) > 1 {
		return 2, errors.New("start takes one project name at most (see: sftpx start --help)")
	}
	name := ""
	if len(pos) == 1 {
		name = pos[0]
	}
	t, err := proj.Resolve(name)
	if err != nil {
		return 2, err
	}
	if t.Cfg == nil {
		_, _, _, err := config.Load(t.Root)
		if err == nil {
			err = fmt.Errorf("no config in %s", t.Root)
		}
		return 2, err
	}
	if pid := proj.LockedBy(t.Root); pid != 0 {
		fmt.Fprintf(e.stdout, "already running (pid %d)\n", pid)
		return 0, nil
	}
	if err := registry.Add(t.Entry.Name, t.Root); err != nil {
		return 1, err
	}
	exe, err := os.Executable()
	if err != nil {
		return 1, err
	}
	label := t.Entry.Name
	res, err := proj.Start(t, proj.StartOptions{
		Exe: exe, Name: label, Host: t.Cfg.Host, Stall: startStall(),
		Progress: func(text string) { fmt.Fprintln(e.stderr, text) },
	})
	if err != nil {
		var se *proj.StartError
		if errors.As(err, &se) && se.Still {
			return 1, err
		}
		return 1, fmt.Errorf("could not start %s: %v  (log: .sftpx/log)", label, err)
	}
	if res.Already {
		fmt.Fprintf(e.stdout, "already running (pid %d)\n", res.PID)
		return 0, nil
	}
	desc := transport.DescribeRemote(t.Cfg.Host, t.Cfg.RemotePath)
	mode := res.State.Mode
	if res.State.ModeReason != "" {
		mode = fmt.Sprintf("%s (fallback: %s)", mode, res.State.ModeReason)
		fmt.Fprintf(e.stderr, "! file events failed (%s): using poll mode\n", res.State.ModeReason)
	}
	fmt.Fprintf(e.stdout, "started: %s -> %s   mode %s   pid %d\n", label, desc, mode, res.PID)
	fmt.Fprintln(e.stdout, oldDifferencesLine(res.State.RemoteMissing, res.State.BaseSame, res.State.BaseOld))
	if res.Note != "" {
		fmt.Fprintln(e.stderr, res.Note)
	}
	fmt.Fprintln(e.stdout, "sftpx log shows what it does; sftpx stop ends it.")
	return 0, nil
}

func (e *env) cmdStop(args []string) (int, error) {
	fs := newFlags("stop")
	all := fs.Bool("all", false, "")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return e.argErr("stop", fs, args, err)
	}
	if len(pos) > 1 {
		return 2, errors.New("stop takes one project name at most (see: sftpx stop --help)")
	}
	opts := proj.StopOptions{Grace: stopGrace(),
		Slow:    func() { fmt.Fprintln(e.stderr, "waiting for the batch in progress ...") },
		Killing: func(pid int) { fmt.Fprintf(e.stderr, "did not stop in 5 s: killing pid %d\n", pid) },
	}
	if *all {
		if len(pos) > 0 {
			return 2, errors.New("--all takes no name (see: sftpx stop --help)")
		}
		return e.stopAll(opts)
	}
	name := ""
	if len(pos) == 1 {
		name = pos[0]
	}
	t, err := proj.Resolve(name)
	if err != nil {
		return 2, err
	}
	r := proj.Stop(t.Root, opts)
	return e.reportStop(t.Entry.Name, r, false)
}

func (e *env) stopAll(opts proj.StopOptions) (int, error) {
	list, err := registry.List()
	if err != nil {
		return 1, err
	}
	var roots []string
	names := map[string]string{}
	for _, p := range list {
		if proj.LockedBy(p.Path) != 0 {
			roots = append(roots, p.Path)
			names[p.Path] = p.Name
		}
	}
	if len(roots) == 0 {
		fmt.Fprintln(e.stdout, "not running")
		return 0, nil
	}
	code := 0
	for _, r := range proj.StopMany(roots, opts) {
		c, err := e.reportStop(names[r.Root], r, true)
		if err != nil {
			fmt.Fprintf(e.stderr, "sftpx: %s: %v\n", names[r.Root], err)
		}
		code = max(code, c)
	}
	return code, nil
}

// reportStop prints one result of stop (7.2 steps 2 to 4) and returns its exit code.
func (e *env) reportStop(name string, r proj.StopResult, prefixName bool) (int, error) {
	label := ""
	if prefixName {
		label = name + ": "
	}
	if r.Err != nil {
		return 1, fmt.Errorf("%v", r.Err)
	}
	switch r.Outcome {
	case proj.OutcomeNotRunning:
		fmt.Fprintf(e.stdout, "%snot running\n", label)
	case proj.OutcomeStale:
		fmt.Fprintf(e.stdout, "%snot running (removed a stale lock, pid %d)\n", label, r.PID)
	case proj.OutcomeKilled:
		fmt.Fprintf(e.stdout, "stopped: %s (pid %d, killed after 5 s)\n", name, r.PID)
		fmt.Fprintln(e.stderr, `! the batch in progress may be incomplete; run "sftpx diff" to see what the server has`)
	default:
		fmt.Fprintf(e.stdout, "stopped: %s (pid %d)\n", name, r.PID)
	}
	if r.Pending > 0 && (r.Outcome == proj.OutcomeStopped || r.Outcome == proj.OutcomeKilled) {
		fmt.Fprintf(e.stderr, "! %d change(s) were still waiting and were not sent; run \"sftpx up\" to send them\n", r.Pending)
	}
	return 0, nil
}

// oldDifferencesLine is the sentence after the start banner (part 3 wording, shared by watch and start).
func oldDifferencesLine(remoteMissing bool, same, old int) string {
	switch {
	case remoteMissing:
		return `the remote folder does not exist yet; it is created with the first change. Run "sftpx up" first to send the existing files`
	case old == 0:
		return fmt.Sprintf("all %d files are the same on the server", same)
	case old == 1:
		return "1 old difference is not sent; see: sftpx diff"
	}
	return fmt.Sprintf("%d old differences are not sent; see: sftpx diff", old)
}

// stopGrace is the time a watch gets to end before stop kills it (5 s). SFTPX_TEST_STOP_GRACE_MS shortens it.
func stopGrace() time.Duration {
	if v, err := strconv.Atoi(os.Getenv("SFTPX_TEST_STOP_GRACE_MS")); err == nil && v > 0 {
		return ms(v)
	}
	return 5 * time.Second
}
