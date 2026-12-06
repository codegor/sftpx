package state

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func aliveFrom100(pid int) bool { return pid >= 100 }

// staleLock writes a lock folder whose pid file names pid, as a watch that died would leave it.
func staleLock(t *testing.T, root, pid string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, ".sftpx"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(lockDir(root), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lockDir(root), "pid"), []byte(pid+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestStaleLockRaceHasOneWinner(t *testing.T) {
	root := t.TempDir()
	staleLock(t, root, "7")
	var wg sync.WaitGroup
	var mu sync.Mutex
	winners := 0
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(pid int) {
			defer wg.Done()
			if _, err := Acquire(root, pid, aliveFrom100); err == nil {
				mu.Lock()
				winners++
				mu.Unlock()
			}
		}(100 + i)
	}
	wg.Wait()
	if winners != 1 {
		t.Fatalf("winners = %d, want 1", winners)
	}
	if pid, ok := ReadLock(root); !ok || pid < 100 {
		t.Fatalf("lock pid = %d (%v) after the race", pid, ok)
	}
}

func TestStaleLockWaitsForAFreshTakeover(t *testing.T) {
	root := t.TempDir()
	staleLock(t, root, "7")
	if err := os.WriteFile(filepath.Join(root, ".sftpx", "lock.takeover"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Acquire(root, 100, aliveFrom100); err == nil {
		t.Fatal("a stale lock was replaced while another watch was taking it over")
	}
	if pid, ok := ReadLock(root); !ok || pid != 7 {
		t.Fatalf("lock pid = %d (%v), want the old pid 7", pid, ok)
	}
}

func TestTakeoverFileIsRemovedAfterTakeover(t *testing.T) {
	root := t.TempDir()
	staleLock(t, root, "7")
	l, err := Acquire(root, 100, aliveFrom100)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, ".sftpx", "lock.takeover")); !os.IsNotExist(err) {
		t.Fatalf("takeover file left behind: %v", err)
	}
	if l.Removed != 7 {
		t.Fatalf("removed = %d, want 7", l.Removed)
	}
}
