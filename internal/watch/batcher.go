package watch

import (
	"sort"
	"time"
)

// Batch is what one run of the engine decides about: the last event per path, sorted.
type Batch struct {
	Events      []Event
	Full        bool
	First, Last time.Time
}

// Batcher is a pure state machine: no goroutines, no timers. The engine asks it when a batch is due.
type Batcher struct {
	Quiet, MaxWait time.Duration

	events map[string]Event
	full   bool
	first  time.Time
	last   time.Time
	has    bool
}

func (b *Batcher) Add(now time.Time, ev Event) {
	if !b.has {
		b.first = now
		b.has = true
		b.events = map[string]Event{}
	}
	b.last = now
	if ev.Overflow {
		b.full = true
		return
	}
	b.events[ev.Path] = ev
}

func (b *Batcher) Pending() int {
	return len(b.events)
}

// Queued is true while a batch waits to run. Pending counts only changed paths, so a full scan that a failure
// requeued has Pending 0 but is still queued.
func (b *Batcher) Queued() bool {
	return b.has
}

func (b *Batcher) empty() bool {
	return !b.has
}

func (b *Batcher) Due(now time.Time) bool {
	if b.empty() {
		return false
	}
	return !now.Before(b.last.Add(b.Quiet)) || !now.Before(b.first.Add(b.MaxWait))
}

func (b *Batcher) Deadline() (time.Time, bool) {
	if b.empty() {
		return time.Time{}, false
	}
	quiet := b.last.Add(b.Quiet)
	maxw := b.first.Add(b.MaxWait)
	if maxw.Before(quiet) {
		return maxw, true
	}
	return quiet, true
}

func (b *Batcher) Take() Batch {
	out := Batch{Full: b.full, First: b.first, Last: b.last}
	for _, ev := range b.events {
		out.Events = append(out.Events, ev)
	}
	sort.Slice(out.Events, func(i, j int) bool { return out.Events[i].Path < out.Events[j].Path })
	b.events = nil
	b.full = false
	b.has = false
	return out
}

// Requeue makes an empty batch with Full set, due one quiet period after now: the next run does a full scan.
func (b *Batcher) Requeue(now time.Time) {
	b.events = map[string]Event{}
	b.full = true
	b.first = now
	b.last = now
	b.has = true
}

// Kick makes the batch due at once, with a full scan: the flush that `wait` needs.
func (b *Batcher) Kick(now time.Time) {
	b.Add(now, Event{Overflow: true})
	b.last = now.Add(-b.Quiet)
}
