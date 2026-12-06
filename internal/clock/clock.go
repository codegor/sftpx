// Package clock is the time source of the watcher. Everything that waits takes a Clock, so tests
// move time with Fake.Advance instead of sleeping.
package clock

import (
	"context"
	"sync"
	"time"
)

type Clock interface {
	Now() time.Time
	NewTimer(d time.Duration) Timer
	NewTicker(d time.Duration) Ticker
	Sleep(ctx context.Context, d time.Duration) error
}

type Timer struct {
	C     <-chan time.Time
	stop  func() bool
	reset func(d time.Duration)
}

func (t Timer) Stop() bool { return t.stop() }

func (t Timer) Reset(d time.Duration) { t.reset(d) }

type Ticker struct {
	C    <-chan time.Time
	stop func()
}

func (t Ticker) Stop() { t.stop() }

type Real struct{}

func (Real) Now() time.Time { return time.Now() }

func (Real) NewTimer(d time.Duration) Timer {
	t := time.NewTimer(d)
	return Timer{C: t.C, stop: t.Stop, reset: func(d time.Duration) { t.Reset(d) }}
}

func (Real) NewTicker(d time.Duration) Ticker {
	t := time.NewTicker(d)
	return Ticker{C: t.C, stop: t.Stop}
}

func (Real) Sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Fake moves only when Advance is called. Timers fire in time order; each one sees Now() equal to its own due time.
type Fake struct {
	mu      sync.Mutex
	now     time.Time
	waiters []*fakeWaiter
	changed chan struct{}
}

type fakeWaiter struct {
	due    time.Time
	period time.Duration
	ch     chan time.Time
	active bool
}

func NewFake(start time.Time) *Fake {
	return &Fake{now: start, changed: make(chan struct{}, 1)}
}

func (f *Fake) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

func (f *Fake) add(w *fakeWaiter) {
	f.mu.Lock()
	f.waiters = append(f.waiters, w)
	f.mu.Unlock()
	select {
	case f.changed <- struct{}{}:
	default:
	}
}

func (f *Fake) NewTimer(d time.Duration) Timer {
	w := &fakeWaiter{due: f.Now().Add(d), ch: make(chan time.Time, 1), active: true}
	f.add(w)
	return Timer{
		C: w.ch,
		stop: func() bool {
			f.mu.Lock()
			defer f.mu.Unlock()
			was := w.active
			w.active = false
			return was
		},
		reset: func(d time.Duration) {
			f.mu.Lock()
			w.due = f.now.Add(d)
			w.active = true
			f.mu.Unlock()
			select {
			case f.changed <- struct{}{}:
			default:
			}
		},
	}
}

func (f *Fake) NewTicker(d time.Duration) Ticker {
	w := &fakeWaiter{due: f.Now().Add(d), period: d, ch: make(chan time.Time, 1), active: true}
	f.add(w)
	return Ticker{C: w.ch, stop: func() {
		f.mu.Lock()
		w.active = false
		f.mu.Unlock()
	}}
}

func (f *Fake) Sleep(ctx context.Context, d time.Duration) error {
	w := &fakeWaiter{due: f.Now().Add(d), ch: make(chan time.Time, 1), active: true}
	f.add(w)
	select {
	case <-w.ch:
		return nil
	case <-ctx.Done():
		f.mu.Lock()
		w.active = false
		f.mu.Unlock()
		return ctx.Err()
	}
}

// Advance moves time forward by d and fires everything that became due.
func (f *Fake) Advance(d time.Duration) {
	f.mu.Lock()
	target := f.now.Add(d)
	f.mu.Unlock()
	for {
		f.mu.Lock()
		var next *fakeWaiter
		for _, w := range f.waiters {
			if !w.active || w.due.After(target) {
				continue
			}
			if next == nil || w.due.Before(next.due) {
				next = w
			}
		}
		if next == nil {
			f.now = target
			f.mu.Unlock()
			return
		}
		f.now = next.due
		fireAt := next.due
		switch {
		case next.period > 0:
			next.due = next.due.Add(next.period)
		default:
			next.active = false
		}
		ch := next.ch
		f.mu.Unlock()
		select {
		case ch <- fireAt:
		default:
		}
	}
}

// Waiting counts the registered timers, tickers and sleepers that are still active.
func (f *Fake) Waiting() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, w := range f.waiters {
		if w.active {
			n++
		}
	}
	return n
}

// AwaitWaiters blocks until at least n waiters are registered; false when the timeout passes first.
func (f *Fake) AwaitWaiters(n int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if f.Waiting() >= n {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-f.changed:
		case <-time.After(5 * time.Millisecond):
		}
	}
}
