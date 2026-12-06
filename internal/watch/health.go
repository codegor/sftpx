package watch

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"sftpx/internal/clock"
)

// probeStep is how long a probe waits for each of its two events (part 4, 8.1).
const probeStep = 5 * time.Second

// ErrEventsDown is returned when the events do not work and watch.fallback is "stop" (part 4, 8.4).
var ErrEventsDown = errors.New("file events do not work")

// HealthSink is what Health asks of the engine. The engine applies each call in its own loop (part 4, 4.4).
type HealthSink interface {
	SetMode(mode, reason string)
	NoteProbe(note string)
	Fail(why string)
}

// HealthEnv holds what Health needs; the tests fill it with fakes.
type HealthEnv struct {
	Clock      clock.Clock
	Hub        *Hub
	Project    string
	NewEvents  func() Source
	NewPoll    func() Source
	Fallback   string        // "poll" or "stop"
	Every      time.Duration // watch.probeMin
	Step       time.Duration // probeStep unless a test shortens it
	ConfigMode string        // "events" or "poll"; poll means the probe is off
	Drop       int           // test hook: the next Drop probes see no events
	IO         ProbeIO
	Log        Logger
	Notify     Notifier
}

// Health probes the event source, restarts it, falls back to poll and returns to events (part 4, section 8). It is
// the only caller of Hub.Switch and Hub.SetTap.
type Health struct {
	env         HealthEnv
	sink        HealthSink
	probeEvents chan Event
	srcFailed   chan error

	mu        sync.Mutex
	mode      string
	reason    string
	probeNote string
	probeAt   time.Time
	dropLeft  int
}

// NewHealth installs the tap that takes the probe's own events out of the engine's feed.
func NewHealth(env HealthEnv) *Health {
	if env.Step <= 0 {
		env.Step = probeStep
	}
	if env.Every <= 0 {
		env.Every = 10 * time.Minute
	}
	h := &Health{env: env, probeEvents: make(chan Event, 16), srcFailed: make(chan error, 1), mode: "events", dropLeft: env.Drop}
	if env.ConfigMode == "poll" {
		h.mode = "poll"
	}
	env.Hub.SetTap(h.tap)
	return h
}

// Attach gives the engine to Health. It is called once, before Run.
func (h *Health) Attach(s HealthSink) { h.sink = s }

// Status is what the state file and the start banner show: mode, fallback reason, last probe note and its time.
func (h *Health) Status() (mode, reason, note string, at time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.mode, h.reason, h.probeNote, h.probeAt
}

func (h *Health) tap(ev Event) bool {
	if ev.Path != probeRel {
		return false
	}
	select {
	case h.probeEvents <- ev:
	default:
	}
	return true
}

// Initial is the start probe (8.2 step 1). It returns the mode the watch starts in; err is ErrEventsDown when
// watch.fallback is "stop" and the events do not work.
func (h *Health) Initial(ctx context.Context) (mode, reason string, err error) {
	if h.env.ConfigMode == "poll" || h.current() == "poll" {
		m, r, _, _ := h.Status()
		return m, r, nil
	}
	note, inconclusive := h.probe(ctx, h.probeEvents)
	if inconclusive != nil {
		h.env.Log.Problem("! PROBE could not run: " + inconclusive.Error())
		m, r, _, _ := h.Status()
		return m, r, nil
	}
	if note == "" {
		h.record("")
		m, r, _, _ := h.Status()
		return m, r, nil
	}
	return h.restart(ctx, "probe failed", note)
}

// Run does the periodic probe (8.2 step 2) and reacts to a source error (step 3). It returns when ctx ends.
func (h *Health) Run(ctx context.Context) {
	if h.env.ConfigMode == "poll" {
		<-ctx.Done()
		return
	}
	t := h.env.Clock.NewTicker(h.env.Every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			h.tick(ctx)
		case err := <-h.srcFailed:
			if h.current() == "events" {
				h.restart(ctx, "source failed", err.Error())
			}
		}
	}
}

// SourceFailed is called by the engine (through HealthPolicy) when the events source reports an error.
func (h *Health) SourceFailed(err error) {
	select {
	case h.srcFailed <- err:
	default:
	}
}

// StartFailed is Hub.Start failing in events mode: a fallback reason, not an exit (8.4, start).
func (h *Health) StartFailed(ctx context.Context, err error) (mode, reason string, e error) {
	return h.fallback(ctx, "cannot watch the project: "+err.Error())
}

func (h *Health) current() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.mode
}

func (h *Health) tick(ctx context.Context) {
	if h.current() == "poll" {
		h.tryReturn(ctx)
		return
	}
	note, inconclusive := h.probe(ctx, h.probeEvents)
	if inconclusive != nil {
		h.env.Log.Problem("! PROBE could not run: " + inconclusive.Error())
		return
	}
	if note == "" {
		h.record("")
		return
	}
	h.restart(ctx, "probe failed", note)
}

// restart is 8.3: a new event watcher, one more probe, then the fallback when that fails too.
func (h *Health) restart(ctx context.Context, label, why string) (string, string, error) {
	h.env.Log.Problem(fmt.Sprintf("! EVENTS %s (%s); restarting the event watcher", label, why))
	var note string
	if err := h.env.Hub.Switch(ctx, h.env.NewEvents()); err != nil {
		note = "cannot start: " + err.Error()
	} else {
		second, inconclusive := h.probe(ctx, h.probeEvents)
		if inconclusive != nil {
			h.env.Log.Problem("! PROBE could not run: " + inconclusive.Error())
			m, r, _, _ := h.Status()
			return m, r, nil
		}
		if second == "" {
			h.record("")
			h.env.Log.Info("events watcher restarted, probe passed")
			m, r, _, _ := h.Status()
			return m, r, nil
		}
		note = second
	}
	return h.fallback(ctx, note)
}

// fallback is 8.4: poll mode, or the stop of the watch when watch.fallback is "stop".
func (h *Health) fallback(ctx context.Context, reason string) (string, string, error) {
	h.record(reason)
	if h.env.Fallback == "stop" {
		h.env.Log.Problem(fmt.Sprintf(`! EVENTS FAILED (%s) -> stopping (watch.fallback is "stop")`, reason))
		h.env.Notify.Stopped(fmt.Sprintf("%s: auto-sync stopped: file events failed (%s)", h.env.Project, reason))
		if h.sink != nil {
			h.sink.Fail(reason)
		}
		return h.current(), reason, fmt.Errorf("%w (%s)", ErrEventsDown, reason)
	}
	if err := h.env.Hub.Switch(ctx, h.env.NewPoll()); err != nil {
		h.env.Log.Problem(fmt.Sprintf("! EVENTS FAILED (%s); poll mode cannot start: %v", reason, err))
		return h.current(), reason, fmt.Errorf("%w (%s); poll mode cannot start: %v", ErrEventsDown, reason, err)
	}
	h.setMode("poll", reason)
	h.env.Log.Problem(fmt.Sprintf("! EVENTS FAILED (%s) -> poll mode", reason))
	h.env.Notify.Mode(fmt.Sprintf("%s: file events failed, now polling (%s)", h.env.Project, reason))
	return "poll", reason, nil
}

// tryReturn is 8.5: while polling, a probe on a second native source; a pass switches the hub back to events.
func (h *Health) tryReturn(ctx context.Context) {
	src := h.env.NewEvents()
	if err := src.Start(ctx); err != nil {
		h.record("probe: cannot start the event watcher: " + err.Error())
		return
	}
	note, inconclusive := h.probe(ctx, src.Events())
	src.Close()
	if inconclusive != nil {
		h.env.Log.Problem("! PROBE could not run: " + inconclusive.Error())
		return
	}
	if note != "" {
		h.record(note)
		h.env.Log.Detail("probe failed again: " + note)
		return
	}
	if err := h.env.Hub.Switch(ctx, h.env.NewEvents()); err != nil {
		h.record("cannot start: " + err.Error())
		return
	}
	h.setMode("events", "")
	h.record("")
	h.env.Log.Info("events work again (probe passed) -> events mode")
	h.env.Notify.Mode(fmt.Sprintf("%s: file events work again, back to events mode", h.env.Project))
}

func (h *Health) record(note string) {
	h.mu.Lock()
	h.probeNote = note
	h.probeAt = h.env.Clock.Now()
	h.mu.Unlock()
	if h.sink != nil {
		h.sink.NoteProbe(note)
	}
}

func (h *Health) setMode(mode, reason string) {
	h.mu.Lock()
	h.mode, h.reason = mode, reason
	h.mu.Unlock()
	if h.sink != nil {
		h.sink.SetMode(mode, reason)
	}
}

// HealthPolicy is the engine's FailPolicy. An events error goes to Health; a poll error ends the watch.
type HealthPolicy struct{ H *Health }

func (p HealthPolicy) OnSourceError(se SourceError) bool {
	if se.Mode == "poll" || p.H == nil {
		if p.H != nil {
			p.H.env.Log.Problem(fmt.Sprintf("! POLL FAILED: %v", se.Err))
			p.H.env.Notify.Stopped(fmt.Sprintf("%s: auto-sync stopped: %v", p.H.env.Project, se.Err))
		}
		return true
	}
	p.H.SourceFailed(se.Err)
	return false
}

// probe runs one probe on events. While the test hook's drop count lasts, the probe gets a channel that never
// delivers, so the real timeout path runs.
func (h *Health) probe(ctx context.Context, events <-chan Event) (string, error) {
	h.mu.Lock()
	if h.dropLeft > 0 {
		h.dropLeft--
		events = nil
	}
	h.mu.Unlock()
	return runProbe(ctx, h.env.Clock, h.env.IO, events, h.env.Step)
}
