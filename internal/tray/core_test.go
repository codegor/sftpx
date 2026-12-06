package tray

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"sftpx/internal/proj"
	"sftpx/internal/traymodel"
)

type fakeHost struct {
	style     traymodel.Style
	refreshes atomic.Int32
	jobs      atomic.Int32
	mu        sync.Mutex
	addFails  int
	adds      int
	modifies  []string
	menus     []string
	balloons  []string
	confirms  []Question
	answer    bool
	quits     int
}

func (h *fakeHost) MenuStyle() traymodel.Style { return h.style }
func (h *fakeHost) PostRefresh()               { h.refreshes.Add(1) }
func (h *fakeHost) PostJob()                   { h.jobs.Add(1) }
func (h *fakeHost) PostQuit()                  {}

func (h *fakeHost) AddIcon(l traymodel.Level, tip string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.addFails > 0 {
		h.addFails--
		return false
	}
	h.adds++
	return true
}

func (h *fakeHost) ModifyIcon(l traymodel.Level, tip string, levelChanged, tipChanged bool) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.modifies = append(h.modifies, boolPair(levelChanged, tipChanged))
	return true
}

func boolPair(a, b bool) string {
	switch {
	case a && b:
		return "level+tip"
	case a:
		return "level"
	case b:
		return "tip"
	}
	return ""
}

func (h *fakeHost) RemoveIcon() {}

func (h *fakeHost) MenuChanged(m *traymodel.Menu, inPlace bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.menus = append(h.menus, map[bool]string{true: "in-place", false: "swap"}[inPlace])
}

func (h *fakeHost) ShowBalloon(text string, warn bool) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.balloons = append(h.balloons, text)
	return true
}

func (h *fakeHost) Confirm(q Question) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.confirms = append(h.confirms, q)
	return h.answer
}

func (h *fakeHost) Quit() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.quits++
}

func (h *fakeHost) counts() (adds, modifies, menus int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.adds, len(h.modifies), len(h.menus)
}

type fakeSource struct {
	mu    sync.Mutex
	infos []proj.Info
	panic bool
}

func (s *fakeSource) Snapshot(time.Time) []proj.Info {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.panic {
		panic("registry broke")
	}
	return append([]proj.Info(nil), s.infos...)
}

func (s *fakeSource) set(infos []proj.Info) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.infos = infos
}

type fakeActions struct {
	mu        sync.Mutex
	starts    []string
	stops     []string
	inFlight  int
	peakStops int
	stopDelay time.Duration
}

func (a *fakeActions) Start(path string) Result {
	a.mu.Lock()
	a.starts = append(a.starts, path)
	a.mu.Unlock()
	return Result{Path: path, Name: filepath.Base(path), OK: true}
}

func (a *fakeActions) Stop(path string) Result {
	a.mu.Lock()
	a.inFlight++
	if a.inFlight > a.peakStops {
		a.peakStops = a.inFlight
	}
	a.stops = append(a.stops, path)
	a.mu.Unlock()
	time.Sleep(a.stopDelay)
	a.mu.Lock()
	a.inFlight--
	a.mu.Unlock()
	return Result{Path: path, Name: filepath.Base(path), OK: true}
}

func (a *fakeActions) OpenDashboard() error { return nil }
func (a *fakeActions) OpenLog(string) error { return nil }
func (a *fakeActions) HasLog(string) bool   { return true }

func running(name string) proj.Info {
	return proj.Info{Name: name, Path: "/p/" + name, Remote: "srv:/" + name, State: "running"}
}

func newTestController(t *testing.T, h *fakeHost, src *fakeSource, act *fakeActions, mut func(*Config)) *controller {
	t.Helper()
	cfg := Config{Source: src, Actions: act, Interval: 20 * time.Millisecond, Logf: func(string, ...any) {}, Ago: func(time.Time, string) string { return "-" }}
	if mut != nil {
		mut(&cfg)
	}
	c := newController(cfg, h)
	t.Cleanup(c.Close)
	return c
}

func waitBalloons(t *testing.T, c *controller, h *fakeHost, n int) {
	t.Helper()
	waitFor(t, "balloons", func() bool {
		c.OnJob()
		h.mu.Lock()
		defer h.mu.Unlock()
		return len(h.balloons) >= n
	})
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestStartAddsIconOnceAndRetriesFailures(t *testing.T) {
	h := &fakeHost{addFails: 1}
	src := &fakeSource{infos: []proj.Info{running("alpha")}}
	c := newTestController(t, h, src, &fakeActions{}, nil)
	c.Start()
	if adds, _, _ := h.counts(); adds != 0 {
		t.Fatalf("adds after the failed first try: %d", adds)
	}
	c.OnRefresh()
	if adds, _, _ := h.counts(); adds != 1 || c.iconAdds != 1 {
		t.Fatalf("adds %d, iconAdds %d; want 1", adds, c.iconAdds)
	}
	c.OnRefresh()
	if adds, _, _ := h.counts(); adds != 1 {
		t.Fatalf("a placed icon was added again: %d", adds)
	}
}

func TestUnchangedRefreshMakesNoHostCall(t *testing.T) {
	h := &fakeHost{}
	src := &fakeSource{infos: []proj.Info{running("alpha")}}
	c := newTestController(t, h, src, &fakeActions{}, nil)
	c.Start()
	c.OnRefresh()
	_, mod0, menu0 := h.counts()
	waitFor(t, "a refresh", func() bool { return h.refreshes.Load() > 0 })
	c.OnRefresh()
	c.OnRefresh()
	if _, mod, menu := h.counts(); mod != mod0 || menu != menu0 {
		t.Fatalf("host calls with no change: modify %d->%d, menus %d->%d", mod0, mod, menu0, menu)
	}
}

func TestLevelAndTipChangesSeparately(t *testing.T) {
	h := &fakeHost{}
	src := &fakeSource{infos: []proj.Info{running("alpha")}}
	c := newTestController(t, h, src, &fakeActions{}, nil)
	c.Start()
	for _, infos := range [][]proj.Info{
		{running("alpha"), running("beta")},
		{running("alpha"), running("beta"), {Name: "gamma", Path: "/p/gamma", State: "stopped", Remote: "srv:/g"}},
	} {
		src.set(infos)
		m := c.build(infos, time.Now())
		c.pending.Store(&m)
		c.OnRefresh()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.modifies) != 2 || h.modifies[0] != "tip" || h.modifies[1] != "level+tip" {
		t.Fatalf("modify calls: %v", h.modifies)
	}
}

func TestMenuChangeWhileOpenWaitsForMenuNeedsUpdate(t *testing.T) {
	h := &fakeHost{}
	src := &fakeSource{infos: []proj.Info{running("alpha")}}
	c := newTestController(t, h, src, &fakeActions{}, nil)
	c.Start()
	_, _, menu0 := h.counts()
	c.MenuOpening()
	src.set([]proj.Info{running("alpha"), running("beta")})
	m := c.build(src.infos, time.Now())
	c.pending.Store(&m)
	c.OnRefresh()
	if _, _, menus := h.counts(); menus != menu0 {
		t.Fatalf("a menu was swapped while open: %d", menus)
	}
	c.MenuNeedsUpdate()
	c.MenuNeedsUpdate()
	h.mu.Lock()
	got := append([]string(nil), h.menus...)
	h.mu.Unlock()
	if len(got) != menu0+1 || got[len(got)-1] != "in-place" {
		t.Fatalf("menus: %v", got)
	}
	c.MenuClosed()
}

func TestChooseActsOnTheMenuThatWasOpen(t *testing.T) {
	act := &fakeActions{}
	h := &fakeHost{}
	src := &fakeSource{infos: []proj.Info{{Name: "alpha", Path: "/p/alpha", State: "stopped", Remote: "srv:/a"}}}
	c := newTestController(t, h, src, act, nil)
	c.Start()
	var startID int
	for _, it := range c.Shown().Items {
		for _, sub := range it.Sub {
			if sub.Action.Kind == traymodel.ActStart {
				startID = sub.ID
			}
		}
	}
	if startID == 0 {
		t.Fatal("no Start item in the menu")
	}
	c.MenuOpening()
	src.set([]proj.Info{{Name: "zeta", Path: "/p/zeta", State: "stopped", Remote: "srv:/z"}, {Name: "alpha", Path: "/p/alpha", State: "stopped", Remote: "srv:/a"}})
	m := c.build(src.infos, time.Now())
	c.pending.Store(&m)
	c.OnRefresh()
	c.MenuClosed()
	c.Choose(startID)
	waitFor(t, "the start", func() bool {
		act.mu.Lock()
		defer act.mu.Unlock()
		return len(act.starts) == 1
	})
	if act.starts[0] != "/p/alpha" {
		t.Fatalf("started %q", act.starts[0])
	}
	c.Choose(99999)
}

func TestDispatchExitQuitsOnce(t *testing.T) {
	h := &fakeHost{}
	c := newTestController(t, h, &fakeSource{}, &fakeActions{}, nil)
	c.Start()
	c.Dispatch(traymodel.Action{Kind: traymodel.ActExit})
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.quits != 1 {
		t.Fatalf("quits %d", h.quits)
	}
}

func TestStopAllAsksAndRunsInParallel(t *testing.T) {
	act := &fakeActions{stopDelay: 50 * time.Millisecond}
	h := &fakeHost{answer: false}
	src := &fakeSource{infos: []proj.Info{running("a"), running("b"), running("c")}}
	c := newTestController(t, h, src, act, nil)
	c.Start()
	c.Dispatch(traymodel.Action{Kind: traymodel.ActStopAll})
	h.mu.Lock()
	if len(h.confirms) != 1 || h.confirms[0].Title != "Stop 3 running watch(es)?" || h.confirms[0].Yes != "Stop" ||
		!strings.HasPrefix(h.confirms[0].Detail, "Changes you make") {
		t.Fatalf("question: %+v", h.confirms)
	}
	h.answer = true
	h.mu.Unlock()
	c.Dispatch(traymodel.Action{Kind: traymodel.ActStopAll})
	waitFor(t, "three stops", func() bool {
		act.mu.Lock()
		defer act.mu.Unlock()
		return len(act.stops) == 3 && act.inFlight == 0
	})
	act.mu.Lock()
	defer act.mu.Unlock()
	if act.peakStops != 3 {
		t.Fatalf("peak parallel stops %d, want 3", act.peakStops)
	}
}

func TestAssumeYesNeverAsks(t *testing.T) {
	act := &fakeActions{}
	h := &fakeHost{}
	src := &fakeSource{infos: []proj.Info{running("a")}}
	c := newTestController(t, h, src, act, func(cfg *Config) { cfg.AssumeYes = true })
	c.Start()
	c.Dispatch(traymodel.Action{Kind: traymodel.ActStopAll})
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.confirms) != 0 {
		t.Fatal("Confirm was called with AssumeYes")
	}
}

func TestRestartStartsStaleProjectOnce(t *testing.T) {
	stale := proj.Info{Name: "stale", Path: "/p/stale", State: "stopped", Remote: "srv:/s", Issues: []string{"ended without stopping"}}
	clean := proj.Info{Name: "clean", Path: "/p/clean", State: "stopped", Remote: "srv:/c"}
	act := &fakeActions{}
	h := &fakeHost{}
	src := &fakeSource{infos: []proj.Info{stale, clean}}
	c := newTestController(t, h, src, act, func(cfg *Config) { cfg.Restart = true })
	c.Start()
	waitBalloons(t, c, h, 1)
	act.mu.Lock()
	if len(act.starts) != 1 || act.starts[0] != "/p/stale" {
		t.Fatalf("starts %v", act.starts)
	}
	act.mu.Unlock()
}

func TestRestartHintWithoutRestart(t *testing.T) {
	stale := proj.Info{Name: "stale", Path: "/p/stale", State: "stopped", Remote: "srv:/s", Issues: []string{"ended without stopping"}}
	act := &fakeActions{}
	h := &fakeHost{}
	c := newTestController(t, h, &fakeSource{infos: []proj.Info{stale}}, act, nil)
	c.Start()
	waitBalloons(t, c, h, 1)
	act.mu.Lock()
	defer act.mu.Unlock()
	if len(act.starts) != 0 || !strings.Contains(h.balloons[0], "ended without stopping") {
		t.Fatalf("starts %v, balloon %q", act.starts, h.balloons)
	}
}

func TestSnapshotPanicKeepsLastMenu(t *testing.T) {
	h := &fakeHost{}
	src := &fakeSource{infos: []proj.Info{running("alpha")}}
	logs := 0
	c := newTestController(t, h, src, &fakeActions{}, func(cfg *Config) {
		cfg.Logf = func(string, ...any) { logs++ }
	})
	c.Start()
	before := c.shown
	src.mu.Lock()
	src.panic = true
	src.mu.Unlock()
	for i := 0; i < 3; i++ {
		if _, ok := c.snapshot(time.Now()); ok {
			t.Fatal("a panicking snapshot reported ok")
		}
	}
	if c.shown != before {
		t.Fatal("the shown menu changed on a panic")
	}
	if logs != 1 {
		t.Fatalf("the panic was logged %d times", logs)
	}
}

func TestCloseEndsWorker(t *testing.T) {
	start := runtime.NumGoroutine()
	h := &fakeHost{}
	c := newTestController(t, h, &fakeSource{infos: []proj.Info{running("alpha")}}, &fakeActions{}, nil)
	c.Start()
	waitFor(t, "a refresh", func() bool { return h.refreshes.Load() > 0 })
	c.Close()
	c.Close()
	waitFor(t, "the worker to end", func() bool { return runtime.NumGoroutine() <= start })
}

func TestBalloonsWaitForTheIcon(t *testing.T) {
	h := &fakeHost{addFails: 1}
	c := newTestController(t, h, &fakeSource{}, &fakeActions{}, nil)
	c.Start()
	c.queueBalloon("first", false)
	c.OnJob()
	h.mu.Lock()
	if len(h.balloons) != 0 {
		t.Fatalf("a balloon was shown without an icon: %v", h.balloons)
	}
	h.mu.Unlock()
	c.OnRefresh()
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.balloons) != 1 || h.balloons[0] != "first" {
		t.Fatalf("balloons after the icon: %v", h.balloons)
	}
}

func TestCmdFileChoosesAndIsRemoved(t *testing.T) {
	act := &fakeActions{}
	h := &fakeHost{}
	src := &fakeSource{infos: []proj.Info{{Name: "beta", Path: "/p/beta", State: "stopped", Remote: "srv:/b"}}}
	file := filepath.Join(t.TempDir(), "tray.cmd")
	c := newTestController(t, h, src, act, func(cfg *Config) { cfg.CmdFile = file })
	c.Start()
	var startID int
	for _, sub := range c.Shown().Items[2].Sub {
		if sub.Action.Kind == traymodel.ActStart {
			startID = sub.ID
		}
	}
	if err := os.WriteFile(file, []byte("choose "+strconv.Itoa(startID)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c.OnRefresh()
	if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the command file was not removed")
	}
	waitFor(t, "the start from the file", func() bool {
		act.mu.Lock()
		defer act.mu.Unlock()
		return len(act.starts) == 1
	})
}
