package watch

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

type orderLog struct {
	mu    sync.Mutex
	lines []string
}

func (o *orderLog) add(s string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.lines = append(o.lines, s)
}

func (o *orderLog) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return strings.Join(o.lines, ",")
}

// recSource records Start and Close in order; Close ends its channels like the real sources do.
type recSource struct {
	name   string
	order  *orderLog
	events chan Event
	errs   chan SourceError
	once   sync.Once
}

func newRecSource(name string, order *orderLog) *recSource {
	return &recSource{name: name, order: order, events: make(chan Event, 8), errs: make(chan SourceError, 8)}
}

func (s *recSource) Start(context.Context) error {
	s.order.add("start:" + s.name)
	return nil
}

func (s *recSource) Events() <-chan Event { return s.events }

func (s *recSource) Errors() <-chan SourceError { return s.errs }

func (s *recSource) Mode() string { return s.name }

func (s *recSource) Close() error {
	s.once.Do(func() {
		s.order.add("close:" + s.name)
		close(s.events)
		close(s.errs)
	})
	return nil
}

func TestHubSwitchStartsNewBeforeClosingOld(t *testing.T) {
	order := &orderLog{}
	first := newRecSource("events", order)
	next := newRecSource("poll", order)
	h := NewHub(first)
	if err := h.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if err := h.Switch(t.Context(), next); err != nil {
		t.Fatal(err)
	}
	got := drain(t, h.Events(), 1)
	if !got[0].Overflow {
		t.Fatalf("the switch sent %+v, want an Overflow", got[0])
	}
	if want := "start:events,start:poll,close:events"; order.String() != want {
		t.Fatalf("order = %s, want %s", order.String(), want)
	}
	if h.Mode() != "poll" {
		t.Fatalf("mode = %s after the switch", h.Mode())
	}
}

func TestHubForwardsErrorsOfTheActiveSourceOnly(t *testing.T) {
	order := &orderLog{}
	first := newRecSource("events", order)
	h := NewHub(first)
	if err := h.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	first.errs <- SourceError{Mode: "events", Err: errTest}
	select {
	case se := <-h.Errors():
		if se.Mode != "events" {
			t.Fatalf("error from %s, want events", se.Mode)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the active source's error was not forwarded")
	}
	next := newRecSource("poll", order)
	if err := h.Switch(t.Context(), next); err != nil {
		t.Fatal(err)
	}
	drain(t, h.Events(), 1)
	next.errs <- SourceError{Mode: "poll", Err: errTest}
	select {
	case se := <-h.Errors():
		if se.Mode != "poll" {
			t.Fatalf("error from %s, want poll", se.Mode)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the new source's error was not forwarded")
	}
}
