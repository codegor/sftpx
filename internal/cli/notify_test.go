package cli

import (
	"strings"
	"sync"
	"testing"
	"time"

	"sftpx/internal/clock"
)

type toastRecorder struct {
	mu    sync.Mutex
	shown []string
	warn  []bool
	delay time.Duration
	block chan struct{}
}

func (r *toastRecorder) show(_, body string, warn bool) error {
	if r.block != nil {
		<-r.block
	}
	time.Sleep(r.delay)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.shown = append(r.shown, body)
	r.warn = append(r.warn, warn)
	return nil
}

func (r *toastRecorder) list() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string{}, r.shown...)
}

func TestToastCloseShowsWhatIsQueued(t *testing.T) {
	rec := &toastRecorder{delay: 50 * time.Millisecond}
	n := newToastNotifier("shop", clock.Real{}, toaster{show: rec.show}, nil)
	for _, p := range []string{"a", "b", "c", "d", "e"} {
		n.Conflict(p + ".txt")
	}
	n.Stopped("shop: auto-sync stopped: file events failed (probe: no create event in 5 s)")
	n.Close(2 * time.Second)
	got := strings.Join(rec.list(), "\n")
	if !strings.Contains(got, "auto-sync stopped") {
		t.Fatalf("the stop toast posted just before the end was lost:\n%s", got)
	}
	if !strings.Contains(got, "shop: 2 more conflicts. Run: sftpx status") {
		t.Fatalf("the held count of the open window was lost:\n%s", got)
	}
	n.Stopped("late")
	if strings.Contains(strings.Join(rec.list(), "\n"), "late") {
		t.Fatal("a toast after Close was shown")
	}
}

func TestToastCloseIsBounded(t *testing.T) {
	rec := &toastRecorder{block: make(chan struct{})}
	defer close(rec.block)
	n := newToastNotifier("shop", clock.Real{}, toaster{show: rec.show}, nil)
	n.Stopped("shop: auto-sync stopped: x")
	began := time.Now()
	n.Close(100 * time.Millisecond)
	if took := time.Since(began); took > time.Second {
		t.Fatalf("Close waited %v for a balloon that never returns", took)
	}
}

func TestToastWarningIconAndSettle(t *testing.T) {
	rec := &toastRecorder{}
	settled := 0
	n := newToastNotifier("shop", clock.Real{}, toaster{show: rec.show, settle: func(time.Duration) { settled++ }}, nil)
	n.Mode("shop: file events failed, now polling (x)")
	n.Close(time.Second)
	n.Settle(time.Second)
	if settled != 0 {
		t.Fatal("Settle waited although no stop toast was shown")
	}
	n = newToastNotifier("shop", clock.Real{}, toaster{show: rec.show, settle: func(time.Duration) { settled++ }}, nil)
	n.Conflict("a.txt")
	n.Stopped("shop: auto-sync stopped: y")
	n.Close(time.Second)
	n.Settle(time.Second)
	if settled != 1 {
		t.Fatalf("settle calls = %d after a stop toast, want 1", settled)
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.warn) != 3 || rec.warn[0] || !rec.warn[1] || !rec.warn[2] {
		t.Fatalf("warning icons %v for mode, conflict, stop; want false, true, true", rec.warn)
	}
}

func TestBalloonBookLifecycle(t *testing.T) {
	var b balloonBook
	t0 := toastNow
	b.sent("one", t0)
	b.sent("two", t0.Add(time.Second))
	if b.allClosed() {
		t.Fatal("new balloons are open")
	}
	b.event(ninBalloonShow)
	b.event(ninBalloonTimeout)
	if b.allClosed() {
		t.Fatal("the second balloon was never shown or closed")
	}
	if b.canRemoveIcon(t0.Add(20 * time.Second)) {
		t.Fatal("the icon went while a balloon was still queued")
	}
	lost := b.expire(t0.Add(31 * time.Second))
	if len(lost) != 1 || lost[0] != "two" || !b.allClosed() {
		t.Fatalf("a balloon not shown in 30 s is given up and noted: %v", lost)
	}
	if !b.canRemoveIcon(t0.Add(31 * time.Second)) {
		t.Fatal("all closed and 30 s after the last balloon: the icon may go")
	}
	var c balloonBook
	c.sent("held", t0)
	c.event(ninBalloonShow)
	if c.canRemoveIcon(t0.Add(time.Minute)) {
		t.Fatal("a shown balloon that is not closed keeps the icon")
	}
	if !c.canRemoveIcon(t0.Add(2 * time.Minute)) {
		t.Fatal("the hard limit of 2 min removes the icon")
	}
}
