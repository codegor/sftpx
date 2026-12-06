package watch

import (
	"context"
	"strings"
	"testing"
	"time"

	"sftpx/internal/state"
)

func runAsync(r *rig) chan Outcome {
	done := make(chan Outcome, 1)
	go func() { done <- r.e.Run(context.Background()) }()
	return done
}

func waitOutcome(t *testing.T, done chan Outcome) Outcome {
	t.Helper()
	select {
	case out := <-done:
		return out
	case <-time.After(10 * time.Second):
		t.Fatal("the run did not end")
	}
	return Outcome{}
}

func TestRunEndsOnStopRequest(t *testing.T) {
	r := newRig(t)
	done := runAsync(r)
	r.e.Stop()
	if out := waitOutcome(t, done); out.Failed {
		t.Fatal("a plain stop reports a failure")
	}
	if !r.log.has("stopped: proj") {
		t.Fatal("no stopped line")
	}
}

func TestStopFileEndsTheRun(t *testing.T) {
	r := newRig(t)
	done := runAsync(r)
	if !r.clk.AwaitWaiters(1, 5*time.Second) {
		t.Fatal("the housekeeping tick was never armed")
	}
	if err := state.RequestStop(r.root); err != nil {
		t.Fatal(err)
	}
	r.clk.Advance(time.Second)
	if out := waitOutcome(t, done); out.Failed {
		t.Fatal("the stop file reports a failure")
	}
}

func TestSourceFailureStopsTheRunAndFailsIt(t *testing.T) {
	r := newRig(t)
	done := runAsync(r)
	r.e.d.Hub.errs <- SourceError{Mode: "events", Err: errTest}
	out := waitOutcome(t, done)
	if !out.Failed {
		t.Fatal("a failed event source did not fail the run")
	}
	if !r.log.has("! EVENTS SOURCE ERROR: scan failed") {
		t.Fatal("no EVENTS SOURCE ERROR line")
	}
}

func TestBackoffStepsAndRepeatsTheLast(t *testing.T) {
	r := newRig(t)
	r.e.d.Settings.Retry = []time.Duration{time.Second, 2 * time.Second, 5 * time.Second}
	want := []time.Duration{time.Second, 2 * time.Second, 5 * time.Second, 5 * time.Second}
	for i, w := range want {
		r.e.failures = i
		if got := r.e.backoff(); got != w {
			t.Errorf("after %d failure(s): backoff %s, want %s", i, got, w)
		}
	}
}

func TestFailedBatchSchedulesRetryWithBackoff(t *testing.T) {
	r := newRig(t)
	r.fs.put("a.txt", 4, 100)
	r.srv.uploadErr = errTest
	now := r.e.now()
	r.batchOnce(t)
	if r.e.failures != 1 {
		t.Fatalf("failures = %d after one failed batch", r.e.failures)
	}
	if got := r.e.retryAt.Sub(now); got != time.Second {
		t.Fatalf("first retry in %s, want 1s", got)
	}
	r.batchOnce(t)
	if got := r.e.retryAt.Sub(now); got != 2*time.Second {
		t.Fatalf("second retry in %s, want 2s", got)
	}
	if !r.log.has("! BATCH 1 FAILED: server (scan failed); retrying in 1 s") {
		t.Fatal("no BATCH FAILED line with the wait")
	}
	if strings.Count(r.log.lines[len(r.log.lines)-1], "retrying") != 1 {
		t.Fatal("the last line is not a failure line")
	}
}

func TestIgnoreStopHookKeepsTheWatchRunning(t *testing.T) {
	for _, hook := range []string{"", "1"} {
		t.Setenv("SFTPX_TEST_IGNORE_STOP", hook)
		r := newRig(t)
		if err := state.RequestStop(r.root); err != nil {
			t.Fatal(err)
		}
		r.e.housekeeping(r.e.now())
		if r.e.stopping != (hook == "") {
			t.Fatalf("SFTPX_TEST_IGNORE_STOP=%q: stopping = %v", hook, r.e.stopping)
		}
	}
}
