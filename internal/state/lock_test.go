package state

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func alwaysAlive(int) bool { return true }

func neverAlive(int) bool { return false }

func TestLockHeldStaleAndRelease(t *testing.T) {
	root := t.TempDir()
	l, err := Acquire(root, 4242, alwaysAlive)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Acquire(root, 4243, alwaysAlive); err == nil {
		t.Fatal("second lock must fail")
	} else if le, ok := err.(*LockedError); !ok || le.PID != 4242 {
		t.Fatalf("error = %#v", err)
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
	if _, err := Acquire(root, 1, alwaysAlive); err != nil {
		t.Fatalf("after release: %v", err)
	}
	stale, err := Acquire(root, 2, neverAlive)
	if err != nil {
		t.Fatalf("stale lock not replaced: %v", err)
	}
	if stale.Removed != 1 {
		t.Fatalf("removed pid = %d", stale.Removed)
	}
	stale.Release()
}

func TestLockRaceHasOneWinner(t *testing.T) {
	root := t.TempDir()
	var wg sync.WaitGroup
	var mu sync.Mutex
	winners := 0
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(pid int) {
			defer wg.Done()
			if _, err := Acquire(root, pid, alwaysAlive); err == nil {
				mu.Lock()
				winners++
				mu.Unlock()
			}
		}(100 + i)
	}
	wg.Wait()
	if winners != 1 {
		t.Fatalf("winners = %d", winners)
	}
}

func TestUnreadablePidYoungIsHeld(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".sftpx", "lock"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Acquire(root, 5, neverAlive); err == nil {
		t.Fatal("young lock without pid must be held")
	}
	old := time.Now().Add(-time.Minute)
	os.Chtimes(filepath.Join(root, ".sftpx", "lock"), old, old)
	if _, err := Acquire(root, 6, neverAlive); err != nil {
		t.Fatalf("old lock without pid must be stale: %v", err)
	}
}

func TestStopRequestAndPidAlive(t *testing.T) {
	root := t.TempDir()
	l, err := Acquire(root, os.Getpid(), PidAlive)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Release()
	if StopRequested(root) {
		t.Fatal("stop before request")
	}
	if err := RequestStop(root); err != nil {
		t.Fatal(err)
	}
	if !StopRequested(root) {
		t.Fatal("stop not seen")
	}
	if !PidAlive(os.Getpid()) {
		t.Fatal("own pid not alive")
	}
}

func TestWatchStateRoundTripAndConflicts(t *testing.T) {
	root := t.TempDir()
	l, err := Acquire(root, os.Getpid(), PidAlive)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Release()
	now := time.Date(2026, 12, 2, 14, 0, 0, 0, time.UTC)
	if err := WriteWatchState(root, WatchState{PID: 7, Mode: "events", Batches: 3}, now); err != nil {
		t.Fatal(err)
	}
	ws, err := ReadWatchState(root)
	if err != nil || ws.PID != 7 || ws.Batches != 3 || ws.Updated == "" {
		t.Fatalf("state = %+v, %v", ws, err)
	}
	if err := AddConflict(root, "a.txt", now); err != nil {
		t.Fatal(err)
	}
	if err := AddConflict(root, "a.txt", now); err != nil {
		t.Fatal(err)
	}
	if got := ListConflicts(root); len(got) != 1 || got[0] != "a.txt" {
		t.Fatalf("conflicts = %v", got)
	}
	if err := AddConflict(root, "x\ny", now); err != ErrUnlistable {
		t.Fatalf("newline path: %v", err)
	}
}

// A stale lock that cannot be removed is not "held by a running watch": the error names the real cause.
func TestStaleLockThatCannotBeRemovedReportsTheRemovalError(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".sftpx", "lock"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".sftpx", "lock", "pid"), []byte("4711\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := removeAll
	removeAll = func(string) error { return errors.New("access denied") }
	defer func() { removeAll = old }()
	_, err := Acquire(root, 9, neverAlive)
	if err == nil {
		t.Fatal("Acquire succeeded although the stale lock could not be removed")
	}
	var locked *LockedError
	if errors.As(err, &locked) {
		t.Fatalf("a failed removal was reported as a lock held by pid %d", locked.PID)
	}
	for _, want := range []string{"cannot remove the stale lock", "pid 4711 is not running", "access denied", ".sftpx/lock"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
}

// finishedChildPID runs this test binary as a child that does nothing and returns its pid after Wait.
func finishedChildPID(t *testing.T) int {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	return cmd.Process.Pid
}

func TestPidAliveOwnAndFinishedChild(t *testing.T) {
	if !PidAlive(os.Getpid()) {
		t.Fatal("own pid is not alive")
	}
	if pid := finishedChildPID(t); PidAlive(pid) {
		t.Fatalf("pid %d of a finished child is alive", pid)
	}
	if PidAlive(0) || PidAlive(-5) {
		t.Fatal("pid 0 or a negative pid is alive")
	}
}

func TestAcquireRecordsTheStartTokenOfTheHolder(t *testing.T) {
	root := t.TempDir()
	if _, err := Acquire(root, os.Getpid(), PidAlive); err != nil {
		t.Fatal(err)
	}
	own, ok := StartToken(os.Getpid())
	if got, found := LockStart(root); !ok || !found || got != own {
		t.Fatalf("lock start token %q (%v), own %q (%v)", got, found, own, ok)
	}
	if _, ok := StartToken(finishedChildPID(t)); ok && runtime.GOOS == "linux" {
		t.Fatal("a reaped process has a start token")
	}
	empty := t.TempDir()
	if _, err := Acquire(empty, 0x7ffffff0, alwaysAlive); err != nil {
		t.Fatal(err)
	}
	if _, found := LockStart(empty); found {
		t.Fatal("a lock of a pid without a process has a start token")
	}
}

func TestRemoveDeadLockKeepsALockThatChanged(t *testing.T) {
	root := t.TempDir()
	if _, err := Acquire(root, 500, alwaysAlive); err != nil {
		t.Fatal(err)
	}
	if removed, err := RemoveDeadLock(root, 500, alwaysAlive); removed || err != nil {
		t.Fatalf("a live lock was removed: %v %v", removed, err)
	}
	if _, err := Acquire(root, 501, neverAlive); err != nil {
		t.Fatalf("a new watch replaces the stale lock: %v", err)
	}
	if removed, err := RemoveDeadLock(root, 500, neverAlive); removed || err != nil {
		t.Fatalf("the lock of the new watch (pid 501) was removed by a stop that saw pid 500: %v %v", removed, err)
	}
	if pid, ok := ReadLock(root); !ok || pid != 501 {
		t.Fatalf("lock = %d %v, want 501", pid, ok)
	}
	release, err := takeOver(root)
	if err != nil {
		t.Fatal(err)
	}
	if removed, _ := RemoveDeadLock(root, 501, neverAlive); removed {
		t.Fatal("removed while another process held the takeover file")
	}
	release()
	if removed, err := RemoveDeadLock(root, 501, neverAlive); !removed || err != nil {
		t.Fatalf("dead lock not removed: %v %v", removed, err)
	}
	if _, err := os.Stat(lockDir(root)); !os.IsNotExist(err) {
		t.Fatalf("lock folder still there: %v", err)
	}
}
