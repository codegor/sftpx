package watch

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"sftpx/internal/clock"
)

const hxStep = 30 * time.Millisecond

// hxSource is a scripted event source: the test pushes events into events and sees them through the Hub.
type hxSource struct {
	mode   string
	events chan Event
	errs   chan SourceError
	fail   error
}

func newHxSource(mode string) *hxSource {
	return &hxSource{mode: mode, events: make(chan Event, 16), errs: make(chan SourceError, 4)}
}

func (s *hxSource) Start(context.Context) error { return s.fail }

func (s *hxSource) Events() <-chan Event { return s.events }

func (s *hxSource) Errors() <-chan SourceError { return s.errs }

func (s *hxSource) Mode() string { return s.mode }

func (s *hxSource) Close() error { return nil }

// hxProbeIO writes the probe's events into target (the source the Hub reads) or, with no target, writes nothing.
type hxProbeIO struct {
	target     *hxSource
	createKind Kind
	removeKind Kind
	noise      bool
	createErr  error
	removes    int
}

func (p *hxProbeIO) Create() error {
	if p.createErr != nil {
		return p.createErr
	}
	if p.target != nil {
		if p.noise {
			p.target.events <- Event{Path: "a.txt", Kind: Create}
		}
		p.target.events <- Event{Path: probeRel, Kind: p.createKind}
	}
	return nil
}

func (p *hxProbeIO) Remove() error {
	p.removes++
	if p.target != nil {
		p.target.events <- Event{Path: probeRel, Kind: p.removeKind}
	}
	return nil
}

type hxLog struct {
	mu    sync.Mutex
	lines []string
}

func (l *hxLog) add(s string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, s)
}

func (l *hxLog) Info(text string) { l.add("info " + text) }

func (l *hxLog) Problem(text string) { l.add("problem " + text) }

func (l *hxLog) Detail(text string) { l.add("detail " + text) }

func (l *hxLog) has(s string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, line := range l.lines {
		if strings.Contains(line, s) {
			return true
		}
	}
	return false
}

type hxNotify struct {
	mu    sync.Mutex
	modes []string
	stops []string
}

func (n *hxNotify) Conflict(string) {}

func (n *hxNotify) Problem(string, string, string) {}

func (n *hxNotify) DeletesHeld(int, string) {}

func (n *hxNotify) Mode(text string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.modes = append(n.modes, text)
}

func (n *hxNotify) Stopped(text string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.stops = append(n.stops, text)
}

func hxHealth(t *testing.T, hub *Hub, io ProbeIO, fallback string, log *hxLog, notes *hxNotify) *Health {
	t.Helper()
	return NewHealth(HealthEnv{
		Clock: clock.Real{}, Hub: hub, Project: "proj",
		NewEvents: func() Source { return newHxSource("events") },
		NewPoll:   func() Source { return newHxSource("poll") },
		Fallback:  fallback, Every: time.Hour, Step: hxStep, ConfigMode: "events",
		IO: io, Log: log, Notify: notes,
	})
}

func hxStarted(t *testing.T, src Source) (*Hub, context.Context) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	hub := NewHub(src)
	if err := hub.Start(ctx); err != nil {
		t.Fatal(err)
	}
	return hub, ctx
}

func TestRunProbeOutcomes(t *testing.T) {
	cases := []struct {
		name       string
		createKind Kind
		removeKind Kind
		noise      bool
		wantNote   string
		removes    int
	}{
		{"both events", Create, Remove, false, "", 1},
		{"write counts as created, rename as deleted", Write, Rename, false, "", 1},
		{"other paths are ignored", Create, Remove, true, "", 1},
		{"no create event", 0, Remove, false, "probe: no create event in 30 ms", 1},
		{"no delete event", Create, 0, false, "probe: no delete event in 30 ms", 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			src := newHxSource("events")
			io := &hxProbeIO{target: src, createKind: c.createKind, removeKind: c.removeKind, noise: c.noise}
			note, inconclusive := runProbe(context.Background(), clock.Real{}, io, src.events, hxStep)
			if inconclusive != nil {
				t.Fatalf("inconclusive: %v", inconclusive)
			}
			if note != c.wantNote {
				t.Fatalf("note = %q, want %q", note, c.wantNote)
			}
			if io.removes != c.removes {
				t.Fatalf("removes = %d, want %d (the file must go on every path)", io.removes, c.removes)
			}
		})
	}
}

func TestRunProbeCreateErrorIsInconclusive(t *testing.T) {
	io := &hxProbeIO{createErr: errors.New("disk full")}
	note, inconclusive := runProbe(context.Background(), clock.Real{}, io, make(chan Event), hxStep)
	if inconclusive == nil || note != "" {
		t.Fatalf("note %q, inconclusive %v: a file that cannot be made says nothing about the events", note, inconclusive)
	}
}

func TestHealthInitialPassesThroughTheTap(t *testing.T) {
	src := newHxSource("events")
	hub, _ := hxStarted(t, src)
	log, notes := &hxLog{}, &hxNotify{}
	h := hxHealth(t, hub, &hxProbeIO{target: src, createKind: Create, removeKind: Remove}, "poll", log, notes)
	mode, reason, err := h.Initial(context.Background())
	if err != nil || mode != "events" || reason != "" {
		t.Fatalf("Initial = %q %q %v", mode, reason, err)
	}
	if _, _, note, at := h.Status(); note != "" || at.IsZero() {
		t.Fatalf("status note %q at %v: a passed probe records an empty note and its time", note, at)
	}
	if len(notes.modes)+len(notes.stops) != 0 {
		t.Fatal("a passed start probe must not notify")
	}
}

func TestHealthFailedProbeFallsBackToPoll(t *testing.T) {
	src := newHxSource("events")
	hub, _ := hxStarted(t, src)
	log, notes := &hxLog{}, &hxNotify{}
	h := hxHealth(t, hub, &hxProbeIO{}, "poll", log, notes)
	mode, reason, err := h.Initial(context.Background())
	const want = "probe: no create event in 30 ms"
	if err != nil || mode != "poll" || reason != want {
		t.Fatalf("Initial = %q %q %v", mode, reason, err)
	}
	if !log.has("! EVENTS FAILED (" + want + ") -> poll mode") {
		t.Fatalf("log lacks the fallback line: %v", log.lines)
	}
	if len(notes.modes) != 1 || len(notes.stops) != 0 {
		t.Fatalf("notifications: modes %v stops %v", notes.modes, notes.stops)
	}
}

func TestHealthFailedProbeStopsWithFallbackStop(t *testing.T) {
	src := newHxSource("events")
	hub, _ := hxStarted(t, src)
	log, notes := &hxLog{}, &hxNotify{}
	h := hxHealth(t, hub, &hxProbeIO{}, "stop", log, notes)
	_, _, err := h.Initial(context.Background())
	if !errors.Is(err, ErrEventsDown) {
		t.Fatalf("err = %v, want ErrEventsDown", err)
	}
	if !log.has(`! EVENTS FAILED (probe: no create event in 30 ms) -> stopping (watch.fallback is "stop")`) {
		t.Fatalf("log lacks the stop line: %v", log.lines)
	}
	if len(notes.stops) != 1 {
		t.Fatalf("stops = %v", notes.stops)
	}
}

func TestHealthStartFailureFallsBackToPoll(t *testing.T) {
	src := newHxSource("events")
	src.fail = errors.New("inotify watch limit reached")
	hub := NewHub(src)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	startErr := hub.Start(ctx)
	if startErr == nil {
		t.Fatal("hub start should fail")
	}
	log, notes := &hxLog{}, &hxNotify{}
	h := hxHealth(t, hub, &hxProbeIO{}, "poll", log, notes)
	mode, reason, err := h.StartFailed(ctx, startErr)
	if err != nil || mode != "poll" || reason != "cannot watch the project: inotify watch limit reached" {
		t.Fatalf("StartFailed = %q %q %v", mode, reason, err)
	}
}

func TestHubTapConsumesOnlyProbeEvents(t *testing.T) {
	src := newHxSource("events")
	hub, _ := hxStarted(t, src)
	h := hxHealth(t, hub, &hxProbeIO{}, "poll", &hxLog{}, &hxNotify{})
	if h.tap(Event{Path: "a.txt"}) {
		t.Fatal("a user file event must pass to the engine")
	}
	if !h.tap(Event{Path: probeRel, Kind: Create}) {
		t.Fatal("a probe event must be consumed")
	}
}

func TestBatcherQueuedMarksARequeuedScan(t *testing.T) {
	b := Batcher{Quiet: time.Second, MaxWait: 5 * time.Second}
	if b.Queued() {
		t.Fatal("a new batcher is not queued")
	}
	b.Requeue(t0)
	if !b.Queued() || b.Pending() != 0 {
		t.Fatalf("requeued full scan: queued %v pending %d", b.Queued(), b.Pending())
	}
	b.Take()
	if b.Queued() {
		t.Fatal("still queued after Take")
	}
}

func TestHealthDropHookFailsOnlyTheFirstProbes(t *testing.T) {
	src := newHxSource("events")
	hub, ctx := hxStarted(t, src)
	h := NewHealth(HealthEnv{Clock: clock.Real{}, Hub: hub, Project: "proj", Fallback: "poll", Every: time.Hour,
		Step: hxStep, ConfigMode: "events", Drop: 1, Log: &hxLog{}, Notify: &hxNotify{},
		IO: &hxProbeIO{target: src, createKind: Create, removeKind: Remove}})
	if note, err := h.probe(ctx, h.probeEvents); note != "probe: no create event in 30 ms" || err != nil {
		t.Fatalf("first probe with drop:1: %q %v", note, err)
	}
	if note, err := h.probe(ctx, h.probeEvents); note != "" || err != nil {
		t.Fatalf("second probe: %q %v", note, err)
	}
}

func TestProbeTestHookParses(t *testing.T) {
	t.Setenv("SFTPX_TEST_PROBE", "drop:2, timeout:300,every:500,odd:1,drop2:x")
	if h := ProbeTestHook(); h.Drop != 2 || h.Timeout != 300*time.Millisecond || h.Every != 500*time.Millisecond {
		t.Fatalf("hook = %+v", h)
	}
	t.Setenv("SFTPX_TEST_PROBE", "")
	if h := ProbeTestHook(); h != (ProbeHook{}) {
		t.Fatalf("no variable changes nothing: %+v", h)
	}
}
