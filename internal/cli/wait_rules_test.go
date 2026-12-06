package cli

import (
	"testing"
	"time"

	"sftpx/internal/state"
)

func TestWaitStepJudgesConflictBeforeProblems(t *testing.T) {
	ws := state.WatchState{Idle: true, Connection: "connected", Conflicts: 1,
		Problems: []state.WatchProblem{{Kind: "permission"}}}
	done, reason := waitStep(waitView{ws: ws, readOK: true, acked: true, timeout: time.Minute})
	if !done || reason != "conflict" {
		t.Fatalf("done %v reason %q, want conflict", done, reason)
	}
}

func TestWaitStepTimeoutWhileReconnectingIsConnectionLost(t *testing.T) {
	ws := state.WatchState{Connection: "reconnecting"}
	done, reason := waitStep(waitView{ws: ws, readOK: true, reconnFor: time.Second,
		elapsed: time.Minute, timeout: time.Minute})
	if !done || reason != "connection_lost" {
		t.Fatalf("done %v reason %q", done, reason)
	}
}

func TestWaitStepKeepsWaitingWhilePhaseAdvances(t *testing.T) {
	ws := state.WatchState{Phase: "list", PhaseN: 5, Connection: "connecting"}
	done, _ := waitStep(waitView{ws: ws, readOK: true, stalledFor: time.Second, sinceUpdate: time.Second, elapsed: time.Second, timeout: 2 * time.Minute})
	if done {
		t.Fatal("a starting watch that progresses is waited for")
	}
	done, reason := waitStep(waitView{ws: ws, readOK: true, stalledFor: waitStallLimit, elapsed: time.Second, timeout: 2 * time.Minute})
	if !done || reason != "not_responding" {
		t.Fatalf("no progress for 45 s: done %v reason %q", done, reason)
	}
}

func TestWaitExitMapping(t *testing.T) {
	if waitExit("") != 0 {
		t.Fatal("synced is exit 0")
	}
	for _, r := range []string{"timeout", "conflict", "permission", "server_error", "held_deletes", "connection_lost", "not_responding", "upload_failed", "newer_on_server"} {
		if waitExit(r) != 1 {
			t.Errorf("%s must exit 1", r)
		}
	}
}

func TestWaitTimeoutTextNamesTheStartingPhase(t *testing.T) {
	ws := state.WatchState{Phase: "list", PhaseN: 4210, PID: 8412}
	got := waitText("timeout", waitResult{TimeoutSec: 120}, ws, "")
	want := `timed out after 120 s: the watch is still starting (phase "list", 4210 done)`
	if got != want {
		t.Fatalf("got %q", got)
	}
}
