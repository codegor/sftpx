package watch

import (
	"context"
	"errors"
	"testing"
	"time"

	"sftpx/internal/clock"
)

var errTest = errors.New("scan failed")

func newFakeClock() *clock.Fake {
	return clock.NewFake(t0)
}

func drain(t *testing.T, ch <-chan Event, n int) []Event {
	t.Helper()
	var out []Event
	deadline := time.After(5 * time.Second)
	for len(out) < n {
		select {
		case ev, ok := <-ch:
			if !ok {
				t.Fatalf("channel closed after %d events", len(out))
			}
			out = append(out, ev)
		case <-deadline:
			t.Fatalf("got %d of %d events", len(out), n)
		}
	}
	return out
}

// scriptSource delivers a fixed list of events once it starts.
type scriptSource struct {
	events chan Event
	list   []Event
}

func newScriptSource(list ...Event) *scriptSource {
	return &scriptSource{events: make(chan Event, len(list)), list: list}
}

func (s *scriptSource) Start(context.Context) error {
	for _, ev := range s.list {
		s.events <- ev
	}
	return nil
}

func (s *scriptSource) Events() <-chan Event { return s.events }

func (s *scriptSource) Errors() <-chan SourceError { return nil }

func (s *scriptSource) Mode() string { return "events" }

func (s *scriptSource) Close() error { return nil }
