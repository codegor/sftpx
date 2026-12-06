package watch

import (
	"context"
	"sync"
)

const hubBuffer = 4096

// Hub gives the engine one event channel for the whole run, over a replaceable Source.
type Hub struct {
	mu     sync.Mutex
	active Source
	gen    int
	tap    Tap
	out    chan Event
	errs   chan SourceError
	closed bool
	done   chan struct{}
}

func NewHub(first Source) *Hub {
	return &Hub{active: first, out: make(chan Event, hubBuffer), errs: make(chan SourceError, 16), done: make(chan struct{})}
}

func (h *Hub) SetTap(t Tap) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.tap = t
}

func (h *Hub) Start(ctx context.Context) error {
	h.mu.Lock()
	src := h.active
	h.mu.Unlock()
	if err := src.Start(ctx); err != nil {
		return err
	}
	h.forward(src, 0)
	return nil
}

func (h *Hub) forward(src Source, gen int) {
	go func() {
		events, errs := src.Events(), src.Errors()
		for events != nil || errs != nil {
			select {
			case ev, ok := <-events:
				if !ok {
					events = nil
					continue
				}
				h.mu.Lock()
				tap := h.tap
				h.mu.Unlock()
				if tap != nil && tap(ev) {
					continue
				}
				select {
				case h.out <- ev:
				case <-h.done:
					return
				}
			case se, ok := <-errs:
				if !ok {
					errs = nil
					continue
				}
				h.mu.Lock()
				current := h.gen == gen && !h.closed
				h.mu.Unlock()
				if current {
					select {
					case h.errs <- se:
					case <-h.done:
						return
					}
				}
			}
		}
	}()
}

func (h *Hub) Events() <-chan Event { return h.out }

func (h *Hub) Errors() <-chan SourceError { return h.errs }

// Switch starts next before it closes the old source, so no change is lost between them; the Overflow
// event makes the next batch do a full scan.
func (h *Hub) Switch(ctx context.Context, next Source) error {
	if err := next.Start(ctx); err != nil {
		return err
	}
	h.mu.Lock()
	old := h.active
	h.active = next
	h.gen++
	gen := h.gen
	h.mu.Unlock()
	h.forward(next, gen)
	if old != nil {
		old.Close()
	}
	select {
	case h.out <- Event{Overflow: true}:
	case <-h.done:
	}
	return nil
}

func (h *Hub) Mode() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.active.Mode()
}

func (h *Hub) Close() error {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil
	}
	h.closed = true
	src := h.active
	h.mu.Unlock()
	close(h.done)
	return src.Close()
}
