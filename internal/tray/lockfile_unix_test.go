//go:build unix

package tray

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestAcquireFileRefusesSecondHolder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "tray.lock")
	release, err := acquireFile(path, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := acquireFile(path, 1, 0); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("second holder: %v", err)
	}
	if !heldFile(path) {
		t.Fatal("heldFile is false while the lock is held")
	}
	release()
	if heldFile(path) {
		t.Fatal("heldFile is true after release")
	}
}

func TestHeldFileMissing(t *testing.T) {
	if heldFile(filepath.Join(t.TempDir(), "none.lock")) {
		t.Fatal("a missing lock file reads as held")
	}
}

func TestAcquireFileWaitsForBriefHolder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tray.lock")
	release, err := acquireFile(path, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(10 * time.Millisecond)
		release()
	}()
	again, err := acquireFile(path, 200, time.Millisecond)
	if err != nil {
		t.Fatalf("the holder did not let go in time: %v", err)
	}
	again()
}
