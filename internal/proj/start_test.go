package proj

import (
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"sftpx/internal/state"
)

// deadPID is a pid number that no process has during the tests.
const deadPID = 0x7ffffff0

type fakeChild struct {
	exited chan struct{}
	kills  atomic.Int32
}

func newFakeChild() *fakeChild { return &fakeChild{exited: make(chan struct{})} }

func (f *fakeChild) started(pid int) startedChild {
	return startedChild{pid: pid, exited: f.exited, code: func() int { return 1 },
		kill: func() error {
			if f.kills.Add(1) == 1 {
				close(f.exited)
			}
			return nil
		}}
}

func quickStart() StartOptions {
	return StartOptions{Name: "shop", Host: "srv", Stall: 150 * time.Millisecond, KillAfter: 50 * time.Millisecond,
		Max: 5 * time.Second, Poll: 5 * time.Millisecond}
}

func writeState(t *testing.T, root string, ws state.WatchState) {
	t.Helper()
	for i := 0; i < 50; i++ {
		if state.WriteWatchState(root, ws, time.Now()) == nil {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Error("cannot write the state file")
}

func TestAwaitStartLostRaceIsAlreadyRunning(t *testing.T) {
	root := t.TempDir()
	if _, err := state.Acquire(root, os.Getpid(), state.PidAlive); err != nil {
		t.Fatal(err)
	}
	child := newFakeChild()
	close(child.exited)
	res, err := awaitStart(root, child.started(deadPID), quickStart())
	if err != nil || !res.Already || res.PID != os.Getpid() {
		t.Fatalf("the loser of a start race: res %+v err %v; want already running (pid %d)", res, err, os.Getpid())
	}
}

func TestAwaitStartFailureReadsStartErr(t *testing.T) {
	root := projectFolder(t)
	os.RemoveAll(state.LockPath(root, ""))
	WriteStartErr(root, os.ErrPermission)
	child := newFakeChild()
	close(child.exited)
	_, err := awaitStart(root, child.started(deadPID), quickStart())
	if err == nil || !strings.Contains(err.Error(), "permission") {
		t.Fatalf("err = %v", err)
	}
}

func TestAwaitStartReadyOnlyForItsOwnPid(t *testing.T) {
	root := projectFolder(t)
	writeState(t, root, state.WatchState{PID: deadPID + 1, Connection: "connected"})
	child := newFakeChild()
	go func() {
		time.Sleep(40 * time.Millisecond)
		writeState(t, root, state.WatchState{PID: deadPID, Connection: "connecting", Phase: "list", PhaseN: 3})
		time.Sleep(40 * time.Millisecond)
		writeState(t, root, state.WatchState{PID: deadPID, Connection: "connected", Mode: "poll"})
	}()
	res, err := awaitStart(root, child.started(deadPID), quickStart())
	if err != nil || res.PID != deadPID || res.State.Mode != "poll" {
		t.Fatalf("res %+v err %v", res, err)
	}
	if child.kills.Load() != 0 {
		t.Fatal("a ready watch was killed")
	}
}

func TestAwaitStartProgressNeverStalls(t *testing.T) {
	root := projectFolder(t)
	child := newFakeChild()
	stop := make(chan struct{})
	go func() {
		for n := 1; ; n++ {
			select {
			case <-stop:
				writeState(t, root, state.WatchState{PID: deadPID, Connection: "connected"})
				return
			case <-time.After(20 * time.Millisecond):
				writeState(t, root, state.WatchState{PID: deadPID, Connection: "connecting", Phase: "list", PhaseN: n})
			}
		}
	}()
	time.AfterFunc(700*time.Millisecond, func() { close(stop) })
	res, err := awaitStart(root, child.started(deadPID), quickStart())
	if err != nil || res.PID != deadPID {
		t.Fatalf("a start that makes progress for longer than the stall limit failed: %v", err)
	}
	if child.kills.Load() != 0 {
		t.Fatal("a watch that made progress was killed")
	}
}

func TestAwaitStartStallKillsAfterTheWatchdog(t *testing.T) {
	root := t.TempDir()
	if _, err := state.Acquire(root, deadPID, state.PidAlive); err != nil {
		t.Fatal(err)
	}
	writeState(t, root, state.WatchState{PID: deadPID, Connection: "connecting", Phase: "list", PhaseN: 7})
	child := newFakeChild()
	o := quickStart()
	began := time.Now()
	_, err := awaitStart(root, child.started(deadPID), o)
	if err == nil || !strings.Contains(err.Error(), `no progress for 150 ms in phase "list" (7 done); it was stopped`) {
		t.Fatalf("err = %v", err)
	}
	if took := time.Since(began); took < o.Stall+o.KillAfter {
		t.Fatalf("start killed after %v, before the watch's own watchdog (%v) plus %v", took, o.Stall, o.KillAfter)
	}
	if child.kills.Load() != 1 {
		t.Fatalf("kills = %d", child.kills.Load())
	}
	if _, err := os.Stat(state.LockPath(root, "")); !os.IsNotExist(err) {
		t.Fatalf("the lock folder of the killed watch is left: %v", err)
	}
}

func TestAwaitStartStallWithoutState(t *testing.T) {
	root := t.TempDir()
	child := newFakeChild()
	_, err := awaitStart(root, child.started(deadPID), quickStart())
	if err == nil || !strings.Contains(err.Error(), "no progress for 150 ms (the watch wrote no state)") || strings.Contains(err.Error(), `phase ""`) {
		t.Fatalf("err = %v", err)
	}
}

func TestAwaitStartTotalLimitLeavesTheWatch(t *testing.T) {
	root := projectFolder(t)
	child := newFakeChild()
	stop := make(chan struct{})
	writerDone := make(chan struct{})
	defer func() {
		close(stop)
		<-writerDone
	}()
	go func() {
		defer close(writerDone)
		for n := 1; ; n++ {
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
				writeState(t, root, state.WatchState{PID: deadPID, Connection: "connecting", Phase: "compare", PhaseN: n})
			}
		}
	}()
	o := quickStart()
	o.Max = 300 * time.Millisecond
	_, err := awaitStart(root, child.started(deadPID), o)
	se, ok := err.(*StartError)
	if !ok || !se.Still || !strings.Contains(se.Msg, "shop is still starting after 300 ms") {
		t.Fatalf("err = %v", err)
	}
	if child.kills.Load() != 0 {
		t.Fatal("the total limit must not kill a watch that makes progress")
	}
}

func TestProgressTextNamesThePhase(t *testing.T) {
	o := StartOptions{Name: "shop", Host: "srv"}
	if got := progressText(o, state.WatchState{Phase: "list"}, time.Second); got != "starting shop (scanning the server) ..." {
		t.Fatalf("first line in the list phase: %q", got)
	}
	if got := progressText(o, state.WatchState{}, time.Second); got != "starting shop (connecting to srv) ..." {
		t.Fatalf("first line without state: %q", got)
	}
	if got := progressText(o, state.WatchState{Phase: "list", PhaseN: 4210}, 11*time.Second); got != "still starting: scanning the server (4210 so far) ..." {
		t.Fatalf("later line: %q", got)
	}
}
