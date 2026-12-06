package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"sftpx/internal/clock"
	"sftpx/internal/compare"
	"sftpx/internal/config"
	"sftpx/internal/proj"
	"sftpx/internal/scan"
	"sftpx/internal/state"
	"sftpx/internal/transport"
	"sftpx/internal/watch"
)

const (
	watchStableGap   = 300 * time.Millisecond
	watchHeartbeat   = 10 * time.Second
	watchStopGrace   = 10 * time.Second
	watchHousekeep   = 500 * time.Millisecond
	watchMaxCheck    = 20000
	watchConnectSlow = time.Second
	watchDialLimit   = 30 * time.Second
	phaseBeat        = 2 * time.Second
	startStallNormal = 45 * time.Second
)

var watchRetry = []time.Duration{time.Second, 2 * time.Second, 5 * time.Second, 10 * time.Second, 30 * time.Second}

func ms(n int) time.Duration {
	return time.Duration(n) * time.Millisecond
}

// startStall is the no-progress limit of a starting watch (part 4, 7.1.2). SFTPX_TEST_START_STALL_MS shortens it.
func startStall() time.Duration {
	if v, err := strconv.Atoi(os.Getenv("SFTPX_TEST_START_STALL_MS")); err == nil && v > 0 {
		return ms(v)
	}
	return startStallNormal
}

// backgroundRun is true in the process that `sftpx start` spawns: no terminal output, the error goes to start.err.
func backgroundRun() bool {
	return os.Getenv("SFTPX_BACKGROUND") == "1"
}

func (e *env) cmdWatch(args []string) (int, error) {
	fs := newFlags("watch")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return e.argErr("watch", fs, args, err)
	}
	if len(pos) > 0 {
		return 2, errors.New("watch takes no path (see: sftpx watch --help)")
	}
	if !backgroundRun() {
		p, err := loadProject()
		if err != nil {
			return 2, err
		}
		return e.runWatch(p)
	}
	e.stdout, e.stderr = io.Discard, io.Discard
	p, err := loadProject()
	if err != nil {
		proj.WriteStartErr(workDir(), err)
		return 2, nil
	}
	code, err := e.runWatch(p)
	if err != nil {
		proj.WriteStartErr(p.root, err)
	}
	return code, nil
}

// phaseWriter keeps lock/state.json current while the watch starts: a write at every phase change and a heartbeat
// every 2 s, so start, ps and wait see progress and no silence. A phase that makes no progress for the stall limit
// is reported and cancelled by its own watchdog (7.1.2).
type phaseWriter struct {
	mu        sync.Mutex
	root      string
	pid       int
	mode      string
	started   time.Time
	phase     string
	n         int
	since     time.Time
	stall     time.Duration
	stalledIn string
	onStall   func()
	halt      chan struct{}
	done      chan struct{}
	once      sync.Once
}

func startPhases(root string, pid int, mode string, started time.Time, stall time.Duration, onStall func()) *phaseWriter {
	pw := &phaseWriter{root: root, pid: pid, mode: mode, started: started, since: time.Now(), stall: stall,
		onStall: onStall, halt: make(chan struct{}), done: make(chan struct{})}
	pw.mu.Lock()
	pw.writeLocked()
	pw.mu.Unlock()
	go func() {
		defer close(pw.done)
		t := time.NewTicker(phaseBeat)
		defer t.Stop()
		for {
			select {
			case <-pw.halt:
				return
			case <-t.C:
				pw.mu.Lock()
				if pw.stalledIn == "" && time.Since(pw.since) >= pw.stall {
					pw.stalledIn = fmt.Sprintf("no progress for %s in phase %q (%d done)", proj.DurationWords(pw.stall), pw.phase, pw.n)
					pw.onStall()
				}
				pw.writeLocked()
				pw.mu.Unlock()
			}
		}
	}()
	return pw
}

func (pw *phaseWriter) set(phase string, n int) {
	pw.mu.Lock()
	defer pw.mu.Unlock()
	if phase != pw.phase || n != pw.n {
		pw.since = time.Now()
	}
	pw.phase, pw.n = phase, n
	pw.writeLocked()
}

// count reports progress inside the current phase; the heartbeat writes it.
func (pw *phaseWriter) count(n int) {
	pw.mu.Lock()
	defer pw.mu.Unlock()
	if n != pw.n {
		pw.n = n
		pw.since = time.Now()
	}
}

// stallText is the reason of the watchdog, "" while the start makes progress.
func (pw *phaseWriter) stallText() string {
	pw.mu.Lock()
	defer pw.mu.Unlock()
	return pw.stalledIn
}

func (pw *phaseWriter) writeLocked() {
	state.WriteWatchState(pw.root, state.WatchState{
		PID: pw.pid, Started: pw.started.Format(time.RFC3339), Mode: pw.mode,
		Connection: "connecting", Phase: pw.phase, PhaseN: pw.n,
	}, time.Now())
}

// end stops the heartbeat; the engine writes the state from then on.
func (pw *phaseWriter) end() {
	pw.once.Do(func() {
		close(pw.halt)
		<-pw.done
	})
}

// countingWriter receives the server listing. The list phase counts the records the server has listed (PROG of
// Conn.RunProgress); the listing itself arrives only after the server script ends, so its transfer is the phase
// "fetch", counted by the records received. The listing ends each record with NUL (transport.ListScript).
type countingWriter struct {
	w        io.Writer
	records  int
	pw       *phaseWriter
	fetching bool
}

func (c *countingWriter) Write(p []byte) (int, error) {
	if !c.fetching {
		c.fetching = true
		c.pw.set("fetch", 0)
	}
	n, err := c.w.Write(p)
	c.records += bytes.Count(p[:n], []byte{0})
	c.pw.count(c.records)
	return n, err
}

// hangPhase reads SFTPX_TEST_HANG_PHASE: "<phase>" stops the progress of that start phase, "slow:<phase>" makes it
// advance one item per 100 ms for 5 s (tests of the stall rule, 7.1.2).
func hangPhase() (phase string, slow bool) {
	v := os.Getenv("SFTPX_TEST_HANG_PHASE")
	if p, ok := strings.CutPrefix(v, "slow:"); ok {
		return p, true
	}
	return v, false
}

// enter starts a phase of the start sequence; the test hook can hold it here until the watchdog cancels ctx.
func (pw *phaseWriter) enter(ctx context.Context, phase string) error {
	pw.set(phase, 0)
	hang, slow := hangPhase()
	if hang != phase {
		return nil
	}
	for i := 1; !slow || i <= 50; i++ {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
			if slow {
				pw.count(i)
			}
		}
	}
	return nil
}

// eventsDown is the error of watch.fallback "stop" at start: the text names the settings the user can change.
func eventsDown(err error, p *project) error {
	return fmt.Errorf("%v; set \"watch.fallback\": \"poll\" or \"watch.mode\": \"poll\" in %s", err, p.cfg.RelFile())
}

// runWatch is the start sequence of 9.1 and the run until the watch stops (part 4, section 4 item 2).
func (e *env) runWatch(p *project) (int, error) {
	root := p.root
	cfg := p.cfg
	if err := os.MkdirAll(filepath.Join(root, ".sftpx"), 0o755); err != nil {
		return 1, err
	}
	if err := config.EnsureGitignore(root); err != nil {
		return 1, err
	}
	pid := os.Getpid()
	// Registered before the lock, so it runs after the lock is released: a waiting stop balloon must not keep
	// the project locked.
	var settle func()
	defer func() {
		if settle != nil {
			settle()
		}
	}()
	lock, err := state.Acquire(root, pid, state.PidAlive)
	if err != nil {
		var locked *state.LockedError
		if errors.As(err, &locked) && locked.PID > 0 {
			return 1, fmt.Errorf("already running (pid %d) for this project; stop that one first (Ctrl+C in its terminal); if no watch is running, delete .sftpx/lock", locked.PID)
		}
		if errors.As(err, &locked) {
			return 1, errors.New("already running for this project; try again in a moment")
		}
		return 1, err
	}
	defer lock.Release()
	sink := openLogSink(root, e.stdout, e.stderr, colorOn(e.stderr))
	defer sink.Close()
	if err := proj.AdoptOwnJob(); err != nil {
		sink.Detail("note: no job: " + err.Error())
	}
	if lock.Removed > 0 {
		sink.Info(fmt.Sprintf("removed a stale lock (pid %d is not running)", lock.Removed))
	}

	startCtx, cancelStart := context.WithCancel(context.Background())
	defer cancelStart()
	phases := startPhases(root, pid, cfg.Watch.Mode, time.Now(), startStall(), cancelStart)
	defer phases.end()
	stalled := func(err error) error {
		if why := phases.stallText(); why != "" {
			return fmt.Errorf("%s; it was stopped; check the connection: ssh %s", why, cfg.Host)
		}
		return err
	}
	if err := phases.enter(startCtx, "connecting"); err != nil {
		return 1, stalled(err)
	}
	rem, err := p.connect()
	if err != nil {
		return 1, stalled(fmt.Errorf("cannot connect to %s: %v", cfg.Host, err))
	}
	srv := newConnServer(rem, root)
	defer srv.conn.Close()
	dctx, cancelDial := context.WithTimeout(startCtx, watchDialLimit)
	slow := time.AfterFunc(watchConnectSlow, func() {
		fmt.Fprintf(e.stderr, "connecting to %s ...\n", cfg.Host)
	})
	err = srv.conn.Dial(dctx)
	slow.Stop()
	cancelDial()
	if err != nil {
		return 1, stalled(fmt.Errorf("cannot connect to %s: %v", cfg.Host, err))
	}

	matcher := p.matcher
	newPoll := func() watch.Source {
		return &watch.Poll{Interval: ms(cfg.Watch.PollMs), Clock: clock.Real{},
			Scan: func() ([]scan.Entry, error) { return scan.Local(root, matcher) }}
	}
	newEvents := func() watch.Source {
		skip := func(rel string, isDir bool) bool {
			return rel != ".sftpx" && matcher.Match(rel, isDir)
		}
		return watch.NewNativeSource(root, skip)
	}
	src := newEvents()
	if cfg.Watch.Mode == "poll" {
		src = newPoll()
	}
	ctx, cancelRun := context.WithCancel(context.Background())
	defer cancelRun()
	name := cfg.Name
	notifier := newToastNotifier(name, clock.Real{}, chooseToaster(sink.Detail), sink.Detail)
	defer notifier.Close(toastDrain)
	hub := watch.NewHub(src)
	hook := watch.ProbeTestHook()
	every := time.Duration(cfg.Watch.ProbeMin) * time.Minute
	if hook.Every > 0 {
		every = hook.Every
	}
	health := watch.NewHealth(watch.HealthEnv{
		Clock: clock.Real{}, Hub: hub, Project: name, NewEvents: newEvents, NewPoll: newPoll,
		Fallback: cfg.Watch.Fallback, Every: every, Step: hook.Timeout, Drop: hook.Drop,
		ConfigMode: cfg.Watch.Mode, IO: watch.OSProbe{Root: root}, Log: sink, Notify: notifier,
	})
	if err := hub.Start(ctx); err != nil {
		if cfg.Watch.Mode == "poll" {
			return 1, fmt.Errorf("cannot watch the project: %v", err)
		}
		if _, _, ferr := health.StartFailed(ctx, err); ferr != nil {
			return 1, eventsDown(ferr, p)
		}
	}
	defer hub.Close()

	if err := phases.enter(startCtx, "probe"); err != nil {
		return 1, stalled(err)
	}
	mode, reason, err := health.Initial(ctx)
	if err != nil {
		return 1, eventsDown(err, p)
	}
	_, _, probeNote, probeAt := health.Status()

	desc := srv.Describe()
	if err := phases.enter(startCtx, "scan"); err != nil {
		return 1, stalled(err)
	}
	local, err := scan.LocalProgress(root, matcher, phases.count)
	if err != nil {
		return 1, stalled(err)
	}
	if err := phases.enter(startCtx, "list"); err != nil {
		return 1, stalled(err)
	}
	var out bytes.Buffer
	counter := &countingWriter{w: &out, pw: phases}
	if err := srv.conn.RunProgress(startCtx, transport.ListScript(rem.Path()), nil, counter, nil, phases.count); err != nil {
		return 1, stalled(fmt.Errorf("cannot read %s: %v", desc, err))
	}
	listing, err := scan.ParseRemote(out.Bytes(), matcher)
	if err != nil {
		return 1, err
	}
	if err := phases.enter(startCtx, "compare"); err != nil {
		return 1, stalled(err)
	}
	man, _ := state.LoadManifest(root)
	same, old := 0, 0
	for _, r := range compare.Compare(local, listing.Entries, cfg.MtimeToleranceSec) {
		switch r.Status {
		case compare.Same:
			same++
			man.Set(r.Path, state.Rec{Size: r.Remote.Size, Mtime: r.Remote.Mtime})
		case compare.Skipped:
		default:
			old++
		}
	}
	if err := man.Save(root); err != nil {
		sink.Detail("cannot write .sftpx/manifest: " + err.Error())
	}
	phases.end()
	os.Remove(proj.StartErrPath(root))

	w := cfg.Watch
	bannerMode := mode
	if reason != "" {
		bannerMode = fmt.Sprintf("%s (fallback: %s)", mode, reason)
	}
	for _, line := range watchBanner(name, desc, bannerMode, pid, listing.Missing, same, old) {
		fmt.Fprintln(e.stdout, line)
	}
	sink.Detail(fmt.Sprintf("watch started: %s -> %s  mode %s  pid %d", name, desc, mode, pid))
	sink.Detail(fmt.Sprintf("connected: %s (ssh user %s)", desc, srv.User()))

	eng := watch.NewEngine(watch.Deps{
		Clock: clock.Real{},
		FS:    watch.OSFS{Root: root, Matcher: matcher},
		Hub:   hub, Server: srv, Log: sink, Asker: chooseAsker(), Notify: notifier,
		Policy: watch.HealthPolicy{H: health}, Root: root, Matcher: matcher, Project: name, Remote: desc,
		Settings: watch.Settings{
			Quiet: ms(w.QuietMs), MaxWait: ms(w.MaxWaitMs), StableGap: watchStableGap,
			Heartbeat: watchHeartbeat, Retry: watchRetry, StopGrace: watchStopGrace,
			Housekeeping: watchHousekeep, DeleteMax: w.DeleteMax, Create: w.Create, Update: w.Update,
			Delete: w.Delete, TolSec: cfg.MtimeToleranceSec, FileMode: cfg.FileMode, DirMode: cfg.DirMode,
			MaxCheck: watchMaxCheck,
		},
		PID: pid, Mode: mode, ModeReason: reason, ProbeNote: probeNote, ProbeAt: probeAt,
		Base: watch.Baseline{Same: same, Old: old, RemoteMissing: listing.Missing},
	})
	eng.SetBaseline(local)
	health.Attach(eng)

	sigs := make(chan os.Signal, 2)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sigs)
	finished := make(chan struct{})
	go func() {
		first := true
		for {
			select {
			case <-sigs:
				if first {
					first = false
					eng.Stop()
				} else {
					eng.Force()
				}
			case <-finished:
				return
			}
		}
	}()
	healthDone := make(chan struct{})
	go func() {
		health.Run(ctx)
		close(healthDone)
	}()
	if backgroundRun() {
		settle = func() { notifier.Settle(toastSettle) }
	}
	outcome := eng.Run(ctx)
	close(finished)
	cancelRun()
	<-healthDone

	if outcome.Failed || (outcome.Forced && outcome.Unconfirmed > 0) {
		return 1, nil
	}
	return 0, nil
}

// watchBanner is what the user reads before the first change: what is watched and how, what is not sent, how to stop.
func watchBanner(name, desc, mode string, pid int, remoteMissing bool, same, old int) []string {
	lines := []string{fmt.Sprintf("watching: %s -> %s   mode %s   pid %d", name, desc, mode, pid)}
	lines = append(lines, oldDifferencesLine(remoteMissing, same, old))
	return append(lines, "watch sends only new changes. Ctrl+C stops it. Log: .sftpx/log")
}
