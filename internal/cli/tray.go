package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"sftpx/internal/proj"
	"sftpx/internal/registry"
	"sftpx/internal/tray"
	"sftpx/internal/traymodel"
)

// trayGOOS is runtime.GOOS; a test sets it to run the macOS branch on another OS.
var trayGOOS = runtime.GOOS

const (
	trayRunKey    = `Software\Microsoft\Windows\CurrentVersion\Run`
	trayValueName = "SFTP for Claude Code"
	trayStartWait = 5 * time.Second
	trayPoll      = 50 * time.Millisecond
	trayLogHint   = "(log: ~/.sftpx/tray.log)"
)

// trayAgo is agoText for a stored time stamp; "-" when the stamp is empty or unreadable.
func trayAgo(now time.Time, rfc3339 string) string {
	t, err := time.Parse(time.RFC3339, rfc3339)
	if rfc3339 == "" || err != nil {
		return "-"
	}
	return agoText(now, t)
}

// cmdTray is the Windows tray icon (part 6, 8). The launcher starts the tray as a detached child and returns; the
// child (SFTPX_TRAY_CHILD=1) runs the tray itself.
func (e *env) cmdTray(args []string) (int, error) {
	fs := newFlags("tray")
	install := fs.Bool("install", false, "")
	uninstall := fs.Bool("uninstall", false, "")
	noRestart := fs.Bool("no-restart", false, "")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return e.argErr("tray", fs, args, err)
	}
	if trayGOOS != "windows" && trayGOOS != "darwin" {
		fmt.Fprintln(e.stderr, `sftpx: the tray icon works on Windows and macOS only; use "sftpx ui" for the dashboard or "sftpx ps" for the table here`)
		return 2, nil
	}
	if len(pos) > 0 {
		return 2, errors.New("tray takes no path (see: sftpx tray --help)")
	}
	if *install && *uninstall {
		return 2, errors.New("use one of --install and --uninstall")
	}
	if (*install || *uninstall) && *noRestart {
		return 2, errors.New("--no-restart is an option of the tray itself, not of --install or --uninstall")
	}
	h := trayHook()
	if *install || *uninstall {
		if trayGOOS == "darwin" {
			return e.trayAgent(*install)
		}
		if !strings.HasPrefix(h.RunKey, `Software\`) {
			return 2, errors.New(`SFTPX_TRAY_RUNKEY must start with Software\`)
		}
		if *install {
			return e.trayInstall(h.RunKey)
		}
		return e.trayUninstall(h.RunKey)
	}
	switch {
	case h.NoDetach:
		return e.runTray(h, *noRestart, true)
	case h.Child:
		return e.runTray(h, *noRestart, false)
	}
	return e.trayLaunch(h, *noRestart)
}

// trayLaunch starts the tray in a detached child with no console and waits until its mutex exists.
func (e *env) trayLaunch(h trayHooks, noRestart bool) (int, error) {
	if err := traySessionCheck(); err != nil {
		return 1, err
	}
	if tray.Exists(h.ID) {
		fmt.Fprintln(e.stdout, trayRunningText(h.ID))
		return 0, nil
	}
	tray.RemoveErr()
	exe, err := trayExe()
	if err != nil {
		return 1, err
	}
	args := []string{"tray"}
	if noRestart {
		args = append(args, "--no-restart")
	}
	cmd := exec.Command(exe, args...)
	cmd.Env = append(os.Environ(), "SFTPX_TRAY_CHILD=1")
	cmd.SysProcAttr = trayDetachedAttr(true)
	if err := cmd.Start(); err != nil {
		cmd = exec.Command(exe, args...)
		cmd.Env = append(os.Environ(), "SFTPX_TRAY_CHILD=1")
		cmd.SysProcAttr = trayDetachedAttr(false)
		if err := cmd.Start(); err != nil {
			return 1, fmt.Errorf("the tray could not start: %v  %s", err, trayLogHint)
		}
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	poll := time.NewTicker(trayPoll)
	defer poll.Stop()
	deadline := time.NewTimer(trayStartWait)
	defer deadline.Stop()
	for {
		select {
		case <-poll.C:
			if tray.Exists(h.ID) {
				fmt.Fprintln(e.stdout, trayStartedText(cmd.Process.Pid))
				return 0, nil
			}
		case err := <-done:
			if tray.Exists(h.ID) {
				fmt.Fprintln(e.stdout, trayRunningText(h.ID))
				return 0, nil
			}
			msg := tray.ReadErr()
			if msg == "" {
				msg = fmt.Sprintf("the tray ended before it started (%v)", err)
			}
			return 1, fmt.Errorf("the tray could not start: %s  %s", msg, trayLogHint)
		case <-deadline.C:
			return 1, fmt.Errorf("the tray did not start in 5 s %s", trayLogHint)
		}
	}
}

func trayRunningText(id string) string {
	if pid, ok := tray.ReadPid(id); ok {
		return fmt.Sprintf("tray already running (pid %d)", pid)
	}
	return "tray already running"
}

// runTray is the tray process: the child of the launcher, or the foreground tray of SFTPX_TRAY_NO_DETACH=1.
func (e *env) runTray(h trayHooks, noRestart, foreground bool) (int, error) {
	if err := traySessionCheck(); err != nil {
		if foreground {
			return 1, err
		}
		tray.WriteErr(err.Error())
		return 1, nil
	}
	exe, err := trayExe()
	if err != nil {
		return 1, err
	}
	if foreground {
		fmt.Fprintln(e.stdout, trayForegroundText(os.Getpid()))
	}
	err = tray.Run(tray.Config{
		Source:    traySource{},
		Actions:   &trayActions{exe: exe},
		Ago:       trayAgo,
		Restart:   !noRestart,
		Interval:  h.Interval,
		ID:        h.ID,
		DumpPath:  h.Dump,
		AssumeYes: h.AssumeYes,
		Logf:      tray.Logf,
		CmdFile:   h.CmdFile,
	})
	switch {
	case err == nil:
		return 0, nil
	case errors.Is(err, tray.ErrAlreadyRunning):
		if foreground {
			fmt.Fprintln(e.stdout, trayRunningText(h.ID))
		}
		return 0, nil
	case foreground:
		return 1, err
	}
	tray.WriteErr(err.Error())
	return 1, nil
}

// trayInstall writes the start-with-Windows value (8.4) and says exactly what it did.
func (e *env) trayInstall(runKey string) (int, error) {
	exe, err := trayExe()
	if err != nil {
		return 1, err
	}
	data := traymodel.RunValue(exe)
	state, old, err := tray.Install(runKey, trayValueName, data)
	if err != nil {
		return 1, fmt.Errorf("could not write HKCU\\%s: %v", runKey, err)
	}
	key := `HKCU\` + runKey
	switch state {
	case "unchanged":
		fmt.Fprintf(e.stdout, "already installed, not changed: %s\n", key)
		fmt.Fprintf(e.stdout, "  %s = %s\n", trayValueName, data)
	case "changed":
		fmt.Fprintf(e.stdout, "changed: %s\n", key)
		fmt.Fprintf(e.stdout, "  %s = %s\n", trayValueName, data)
		fmt.Fprintf(e.stdout, "was: %s\n", old)
	default:
		fmt.Fprintf(e.stdout, "installed: %s\n", key)
		fmt.Fprintf(e.stdout, "  %s = %s\n", trayValueName, data)
	}
	if tray.SwitchedOff(trayValueName) {
		fmt.Fprintln(e.stdout, "note: Windows has this entry switched off (Task Manager > Startup apps); switch it on there")
	}
	fmt.Fprintln(e.stdout, "the tray starts at your next sign-in; start it now with: sftpx tray")
	fmt.Fprintln(e.stdout, "at its start the tray starts again the watches that ended without stopping (a restart); skip that with: sftpx tray --no-restart")
	fmt.Fprintln(e.stdout, "remove it with: sftpx tray --uninstall")
	return 0, nil
}

func (e *env) trayUninstall(runKey string) (int, error) {
	removed, err := tray.Uninstall(runKey, trayValueName)
	if err != nil {
		return 1, fmt.Errorf("could not write HKCU\\%s: %v", runKey, err)
	}
	if !removed {
		fmt.Fprintln(e.stdout, "not installed, nothing to remove")
		return 0, nil
	}
	fmt.Fprintf(e.stdout, "removed: HKCU\\%s  (%s)\n", runKey, trayValueName)
	fmt.Fprintln(e.stdout, "a running tray stays until you choose Exit in its menu")
	return 0, nil
}

// trayExe is the absolute path of this sftpx.exe with symlinks resolved.
func trayExe() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return filepath.Abs(exe)
}

// traySource is the tray's view of the projects: the same registry and the same inspection as `sftpx ps`.
type traySource struct{}

var lastRegistryErr string

func (traySource) Snapshot(now time.Time) []proj.Info {
	list, err := registry.List()
	if err != nil {
		if msg := err.Error(); msg != lastRegistryErr {
			lastRegistryErr = msg
			tray.Logf("cannot read the project list: %v", err)
		}
		return nil
	}
	lastRegistryErr = ""
	return inspectAll(list, now)
}
