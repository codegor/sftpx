package clock

import (
	"context"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)

func TestFakeTimerFiresInOrderWithItsOwnTime(t *testing.T) {
	f := NewFake(t0)
	a := f.NewTimer(3 * time.Second)
	b := f.NewTimer(1 * time.Second)
	f.Advance(5 * time.Second)
	gotB := <-b.C
	gotA := <-a.C
	if !gotB.Equal(t0.Add(time.Second)) || !gotA.Equal(t0.Add(3*time.Second)) {
		t.Fatalf("fire times %v %v", gotB, gotA)
	}
	if !f.Now().Equal(t0.Add(5 * time.Second)) {
		t.Fatalf("now = %v", f.Now())
	}
}

func TestFakeTimerStopAndReset(t *testing.T) {
	f := NewFake(t0)
	tm := f.NewTimer(time.Second)
	if !tm.Stop() {
		t.Fatal("Stop of an active timer must report true")
	}
	f.Advance(2 * time.Second)
	select {
	case <-tm.C:
		t.Fatal("stopped timer fired")
	default:
	}
	tm.Reset(time.Second)
	f.Advance(time.Second)
	select {
	case <-tm.C:
	default:
		t.Fatal("reset timer did not fire")
	}
}

func TestFakeTickerCountsPeriods(t *testing.T) {
	f := NewFake(t0)
	tk := f.NewTicker(time.Second)
	n := 0
	for i := 0; i < 3; i++ {
		f.Advance(time.Second)
		select {
		case <-tk.C:
			n++
		default:
		}
	}
	tk.Stop()
	if n != 3 {
		t.Fatalf("ticks = %d", n)
	}
}

func TestFakeSleepReturnsOnAdvanceAndOnCancel(t *testing.T) {
	f := NewFake(t0)
	done := make(chan error, 1)
	go func() { done <- f.Sleep(context.Background(), time.Second) }()
	if !f.AwaitWaiters(1, 2*time.Second) {
		t.Fatal("sleeper not registered")
	}
	f.Advance(time.Second)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { done <- f.Sleep(ctx, time.Hour) }()
	f.AwaitWaiters(1, 2*time.Second)
	cancel()
	if err := <-done; err != context.Canceled {
		t.Fatalf("cancelled sleep returned %v", err)
	}
}
