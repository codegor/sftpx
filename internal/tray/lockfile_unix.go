//go:build unix

package tray

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// acquireFile takes an exclusive, non-blocking flock on path. A refused lock is retried tries times, pause apart:
// heldFile (the launcher's poll) may hold the lock for a moment while no tray runs.
func acquireFile(path string, tries int, pause time.Duration) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if tries < 1 {
		tries = 1
	}
	for try := 1; ; try++ {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() {
				syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
				f.Close()
			}, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			f.Close()
			return nil, err
		}
		if try >= tries {
			f.Close()
			return nil, ErrAlreadyRunning
		}
		time.Sleep(pause)
	}
}

// heldFile reports whether a tray holds the lock. A missing file means nobody holds it; the probe releases at once.
func heldFile(path string) bool {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return errors.Is(err, syscall.EWOULDBLOCK)
	}
	syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return false
}
