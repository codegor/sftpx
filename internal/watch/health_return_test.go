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

// hxMakers records every events source the health code creates, so a probe can write into the newest one.
type hxMakers struct {
	mu   sync.Mutex
	made []*hxSource
}

func (m *hxMakers) newEvents() Source {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := newHxSource("events")
	m.made = append(m.made, s)
	return s
}

func (m *hxMakers) latest() *hxSource {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.made[len(m.made)-1]
}

// hxToggleIO answers each probe on the newest source while pass is set, and stays silent otherwise.
type hxToggleIO struct {
	m    *hxMakers
	pass bool
}

func (p *hxToggleIO) Create() error {
	if p.pass {
		p.m.latest().events <- Event{Path: probeRel, Kind: Create}
	}
	return nil
}

func (p *hxToggleIO) Remove() error {
	if p.pass {
		p.m.latest().events <- Event{Path: probeRel, Kind: Remove}
	}
	return nil
}

func hxHealthM(hub *Hub, m *hxMakers, io ProbeIO, log *hxLog, notes *hxNotify) *Health {
	return NewHealth(HealthEnv{
		Clock: clock.Real{}, Hub: hub, Project: "proj",
		NewEvents: m.newEvents,
		NewPoll:   func() Source { return newHxSource("poll") },
		Fallback:  "poll", Every: time.Hour, Step: hxStep, ConfigMode: "events",
		IO: io, Log: log, Notify: notes,
	})
}

func hxWaitLog(t *testing.T, what string, log *hxLog, substr string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !log.has(substr) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s (log line %q)", what, substr)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestHealthReturnsToEventsOnlyAfterAPassingProbe: poll after a failed start probe; a failing return probe keeps
// poll and records its note; a passing one switches back to events and notifies once more.
func TestHealthReturnsToEventsOnlyAfterAPassingProbe(t *testing.T) {
	m := &hxMakers{}
	src0 := m.newEvents().(*hxSource)
	hub, ctx := hxStarted(t, src0)
	log, notes := &hxLog{}, &hxNotify{}
	io := &hxToggleIO{m: m}
	h := hxHealthM(hub, m, io, log, notes)
	mode, _, err := h.Initial(ctx)
	if err != nil || mode != "poll" {
		t.Fatalf("Initial = %q %v, want poll", mode, err)
	}

	h.tryReturn(ctx)
	if mode, _, note, _ := h.Status(); mode != "poll" || !strings.Contains(note, "no create event in 30 ms") {
		t.Fatalf("after a failing return probe: mode %q note %q", mode, note)
	}
	if !log.has("probe failed again: probe: no create event in 30 ms") {
		t.Fatalf("log lacks the failed return probe: %v", log.lines)
	}

	io.pass = true
	h.tryReturn(ctx)
	mode, reason, note, at := h.Status()
	if mode != "events" || reason != "" || note != "" || at.IsZero() {
		t.Fatalf("after a passing return probe: mode %q reason %q note %q", mode, reason, note)
	}
	if !log.has("events work again (probe passed) -> events mode") {
		t.Fatalf("log lacks the return line: %v", log.lines)
	}
	if len(notes.modes) != 2 || !strings.Contains(notes.modes[1], "back to events mode") {
		t.Fatalf("mode notices: %v", notes.modes)
	}
}

// TestHealthSourceErrorRestartsTheEventWatcher: an events source error restarts the watcher; its probe passes, so
// the mode stays events and nothing is notified.
func TestHealthSourceErrorRestartsTheEventWatcher(t *testing.T) {
	m := &hxMakers{}
	src0 := m.newEvents().(*hxSource)
	hub, ctx := hxStarted(t, src0)
	log, notes := &hxLog{}, &hxNotify{}
	h := hxHealthM(hub, m, &hxToggleIO{m: m, pass: true}, log, notes)
	if mode, _, err := h.Initial(ctx); err != nil || mode != "events" {
		t.Fatalf("Initial = %q %v, want events", mode, err)
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go h.Run(runCtx)
	h.SourceFailed(errors.New("watch descriptor lost"))
	hxWaitLog(t, "the restart", log, "events watcher restarted, probe passed")
	if !log.has("! EVENTS source failed (watch descriptor lost); restarting the event watcher") {
		t.Fatalf("log lacks the restart line: %v", log.lines)
	}
	if mode, _, _, _ := h.Status(); mode != "events" || len(notes.modes) != 0 {
		t.Fatalf("mode %q, notices %v: a passing restart must stay quiet", mode, notes.modes)
	}
}

// TestHealthSourceErrorFallsBackToPollWhenTheRestartFails: the restart's probes fail too, so the watch falls back to
// poll with the usual line.
func TestHealthSourceErrorFallsBackToPollWhenTheRestartFails(t *testing.T) {
	m := &hxMakers{}
	src0 := m.newEvents().(*hxSource)
	hub, ctx := hxStarted(t, src0)
	log, notes := &hxLog{}, &hxNotify{}
	io := &hxToggleIO{m: m, pass: true}
	h := hxHealthM(hub, m, io, log, notes)
	if mode, _, err := h.Initial(ctx); err != nil || mode != "events" {
		t.Fatalf("Initial = %q %v, want events", mode, err)
	}
	io.pass = false
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go h.Run(runCtx)
	h.SourceFailed(errors.New("lost"))
	hxWaitLog(t, "the fallback", log, "! EVENTS FAILED (probe: no create event in 30 ms) -> poll mode")
	if mode, _, _, _ := h.Status(); mode != "poll" || len(notes.modes) != 1 {
		t.Fatalf("mode %q, notices %v", mode, notes.modes)
	}
}

// TestHealthPolicyRoutesSourceErrors: a poll error ends the watch with a notice; an events error does not end it and
// reaches Health.
func TestHealthPolicyRoutesSourceErrors(t *testing.T) {
	m := &hxMakers{}
	src0 := m.newEvents().(*hxSource)
	hub, _ := hxStarted(t, src0)
	log, notes := &hxLog{}, &hxNotify{}
	h := hxHealthM(hub, m, &hxToggleIO{m: m}, log, notes)
	p := HealthPolicy{H: h}

	if !p.OnSourceError(SourceError{Mode: "poll", Err: errors.New("disk gone")}) {
		t.Fatal("a poll error must end the watch")
	}
	if len(notes.stops) != 1 || notes.stops[0] != "proj: auto-sync stopped: disk gone" {
		t.Fatalf("stop notices %v", notes.stops)
	}
	if !log.has("! POLL FAILED: disk gone") {
		t.Fatalf("log lacks the poll line: %v", log.lines)
	}

	if p.OnSourceError(SourceError{Mode: "events", Err: errors.New("lost")}) {
		t.Fatal("an events error must not end the watch")
	}
	select {
	case err := <-h.srcFailed:
		if err.Error() != "lost" {
			t.Fatalf("Health received %v", err)
		}
	default:
		t.Fatal("the events error did not reach Health")
	}
}
