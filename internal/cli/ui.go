package cli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"sort"
	"syscall"
	"time"

	"sftpx/internal/proj"
	"sftpx/internal/registry"
	"sftpx/internal/ui"
)

const (
	uiStartMax     = 30 * time.Second
	uiShutdownWait = 2 * time.Second
)

// browserCommand is the command that opens the dashboard (part 4, 7.5.3). It is a pure function of its inputs.
func browserCommand(goos, url string, getenv func(string) string) (name string, args []string, ok bool) {
	switch goos {
	case "windows":
		return "rundll32.exe", []string{"url.dll,FileProtocolHandler", url}, true
	case "darwin":
		return "open", []string{url}, true
	case "linux":
		if getenv("DISPLAY") == "" && getenv("WAYLAND_DISPLAY") == "" {
			return "", nil, false
		}
		if _, err := exec.LookPath("xdg-open"); err != nil {
			return "", nil, false
		}
		return "xdg-open", []string{url}, true
	}
	return "", nil, false
}

func openBrowser(url string) error {
	name, args, ok := browserCommand(runtime.GOOS, url, os.Getenv)
	if !ok {
		return errors.New("no browser could be opened here")
	}
	if os.Getenv("SFTPX_TEST_NO_BROWSER") == "1" {
		return nil
	}
	return exec.Command(name, args...).Start()
}

// cmdUi serves the dashboard on 127.0.0.1 until Ctrl+C (part 4, 7.5). Without a terminal it refuses unless
// --no-open is given: an agent must not open a dashboard that nobody sees.
func (e *env) cmdUi(args []string) (int, error) {
	fs := newFlags("ui")
	noOpen := fs.Bool("no-open", false, "")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return e.argErr("ui", fs, args, err)
	}
	if len(pos) > 0 {
		return 2, errors.New("ui takes no path (see: sftpx ui --help)")
	}
	if !*noOpen && !interactive(e.stdin) {
		return 2, errors.New(`ui needs a terminal: add --no-open to serve without opening a browser, or read the state with "sftpx ps --json"`)
	}
	exe, err := os.Executable()
	if err != nil {
		return 1, err
	}
	d, err := startDashboard(exe)
	if err != nil {
		return 1, err
	}
	fmt.Fprintf(e.stdout, "dashboard: %s\n", d.URL)
	fmt.Fprintln(e.stdout, "Ctrl+C stops the dashboard; the watches keep running.")
	if !*noOpen {
		fmt.Fprintln(e.stdout, "opening the browser ...")
		if err := openBrowser(d.URL); err != nil {
			fmt.Fprintf(e.stderr, "note: could not open the browser (%v); open the address above\n", err)
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()
	d.Shutdown()
	return 0, nil
}

// dashboard is a running server of the part 4 dashboard: its address with the token, and the function that ends it.
type dashboard struct {
	URL      string
	Shutdown func()
}

// startDashboard serves the dashboard on 127.0.0.1 in this process. `sftpx ui` and the tray's Open dashboard use it.
func startDashboard(exe string) (*dashboard, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("cannot listen on 127.0.0.1: %v", err)
	}
	host := ln.Addr().String()
	srv, err := ui.New(uiBackend{exe: exe}, host)
	if err != nil {
		ln.Close()
		return nil, err
	}
	hs := &http.Server{Handler: srv, ReadHeaderTimeout: 5 * time.Second, MaxHeaderBytes: 16 << 10}
	go hs.Serve(ln)
	return &dashboard{
		URL: fmt.Sprintf("http://%s/%s/", host, srv.Token()),
		Shutdown: func() {
			sctx, cancel := context.WithTimeout(context.Background(), uiShutdownWait)
			defer cancel()
			hs.Shutdown(sctx)
		},
	}, nil
}

// uiBackend is the dashboard's view of the registry: the same proj calls as ps, start and stop.
type uiBackend struct {
	exe string
}

func (b uiBackend) Projects(now time.Time) []ui.Project {
	list, err := registry.List()
	if err != nil {
		return nil
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Name != list[j].Name {
			return list[i].Name < list[j].Name
		}
		return list[i].Path < list[j].Path
	})
	out := make([]ui.Project, 0, len(list))
	for _, entry := range list {
		out = append(out, uiProject(proj.Inspect(entry, now, true), now))
	}
	return out
}

func uiProject(in proj.Info, now time.Time) ui.Project {
	ago := "-"
	if t, err := time.Parse(time.RFC3339, in.LastSync); err == nil {
		ago = agoText(now, t)
	}
	return ui.Project{Name: in.Name, Path: in.Path, State: in.State, StateNote: in.StateNote, Mode: in.Mode,
		ModeReason: in.ModeReason, Remote: in.Remote, PID: in.PID, Connection: in.Connection, LastSync: in.LastSync,
		LastSyncAgo: ago, Pending: in.Pending, HeldDeletes: in.HeldDeletes, Conflicts: in.Conflicts,
		Problems: in.Problems, Issues: in.Issues, LogTail: in.LogTail}
}

func registryEntry(path string) (registry.Project, bool) {
	list, err := registry.List()
	if err != nil {
		return registry.Project{}, false
	}
	for _, p := range list {
		if p.Path == path {
			return p, true
		}
	}
	return registry.Project{}, false
}

func (b uiBackend) Start(path string) (bool, string) {
	entry, ok := registryEntry(path)
	if !ok {
		return false, "not in the project list"
	}
	t, err := proj.TargetOf(entry)
	if err != nil {
		return false, err.Error()
	}
	if t.Cfg == nil {
		return false, "no config in " + path
	}
	if pid := proj.LockedBy(t.Root); pid != 0 {
		return true, fmt.Sprintf("already running (pid %d)", pid)
	}
	res, err := proj.Start(t, proj.StartOptions{Exe: b.exe, Name: entry.Name, Host: t.Cfg.Host, Max: uiStartMax, Stall: startStall()})
	if err != nil {
		var se *proj.StartError
		if errors.As(err, &se) && se.Still {
			return true, fmt.Sprintf("%s is still starting; the card shows its state", entry.Name)
		}
		return false, fmt.Sprintf("could not start %s: %v", entry.Name, err)
	}
	if res.Already {
		return true, fmt.Sprintf("already running (pid %d)", res.PID)
	}
	return true, fmt.Sprintf("started: %s (pid %d)", entry.Name, res.PID)
}

func (b uiBackend) Stop(path string) (bool, string) {
	entry, ok := registryEntry(path)
	if !ok {
		return false, "not in the project list"
	}
	r := proj.Stop(entry.Path, proj.StopOptions{Grace: stopGrace()})
	if r.Err != nil {
		return false, r.Err.Error()
	}
	switch r.Outcome {
	case proj.OutcomeNotRunning:
		return true, "not running"
	case proj.OutcomeStale:
		return true, fmt.Sprintf("not running (removed a stale lock, pid %d)", r.PID)
	case proj.OutcomeKilled:
		return true, fmt.Sprintf("stopped: %s (pid %d, killed after 5 s)", entry.Name, r.PID)
	}
	return true, fmt.Sprintf("stopped: %s (pid %d)", entry.Name, r.PID)
}

func (b uiBackend) Remove(path string) (bool, string) {
	entry, ok := registryEntry(path)
	if !ok {
		return false, "not in the project list"
	}
	if proj.Inspect(entry, time.Now(), false).State != "missing" {
		return false, "the folder exists; only a project whose folder is gone can be removed from the list"
	}
	if err := registry.Remove(path); err != nil {
		return false, err.Error()
	}
	return true, fmt.Sprintf("removed %s from the list", entry.Name)
}

func (b uiBackend) Log(path string, n int) []string {
	return proj.TailLog(path, n)
}
