package state

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// staleGrace protects a lock folder whose pid file is not written yet (another process between Mkdir and write).
const staleGrace = 10 * time.Second

// removeAll is replaced in tests: a failing removal (a file held open on Windows) is hard to make portably.
var removeAll = os.RemoveAll

// LockedError says another watch holds the project; PID is 0 when the holder's pid is not readable yet.
type LockedError struct{ PID int }

func (e *LockedError) Error() string {
	return fmt.Sprintf("already running (pid %d)", e.PID)
}

// Lock is the .sftpx/lock folder of a running watch. Removed is the pid of a stale lock that Acquire replaced (0 if none).
type Lock struct {
	dir     string
	Removed int
}

func lockDir(root string) string {
	return filepath.Join(root, ".sftpx", "lock")
}

// Acquire takes the lock. A stale lock is replaced only while holding the takeover file, and only after the pid
// is checked again under it: two watchers that both saw a dead pid cannot both replace the lock.
func Acquire(root string, pid int, alive func(pid int) bool) (*Lock, error) {
	if err := os.MkdirAll(filepath.Join(root, ".sftpx"), 0o755); err != nil {
		return nil, err
	}
	dir := lockDir(root)
	if err := os.Mkdir(dir, 0o755); err == nil {
		return writeLock(dir, pid, 0)
	} else if !os.IsExist(err) {
		return nil, err
	}
	if _, err := staleLockPID(root, alive); err != nil {
		return nil, err
	}
	release, err := takeOver(root)
	if err != nil {
		return nil, &LockedError{}
	}
	defer release()
	dead, err := staleLockPID(root, alive)
	if err != nil {
		return nil, err
	}
	if err := retryBriefly(func() error { return removeAll(dir) }); err != nil {
		return nil, fmt.Errorf("cannot remove the stale lock (pid %d is not running): %v; delete .sftpx/lock", dead, err)
	}
	var taken bool
	err = retryBriefly(func() error {
		err := os.Mkdir(dir, 0o755)
		taken = os.IsExist(err)
		if taken {
			return nil
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if taken {
		return nil, &LockedError{}
	}
	return writeLock(dir, pid, dead)
}

// retryBriefly runs op up to 5 times, 20 ms apart. On Windows a process that has the pid file open for a moment
// (a second watch reading the lock) makes the removal of the folder, or the Mkdir right after it, fail.
func retryBriefly(op func() error) error {
	var err error
	for attempt := 0; attempt < 5; attempt++ {
		if attempt > 0 {
			time.Sleep(20 * time.Millisecond)
		}
		if err = op(); err == nil {
			return nil
		}
	}
	return err
}

// staleLockPID returns the pid of a lock that may be replaced (0 when the pid is unreadable and the folder is
// old), or a LockedError when the lock is live.
func staleLockPID(root string, alive func(pid int) bool) (int, error) {
	held, ok := ReadLock(root)
	if ok && alive(held) {
		return 0, &LockedError{PID: held}
	}
	if !ok {
		info, err := os.Stat(lockDir(root))
		if err == nil && time.Since(info.ModTime()) < staleGrace {
			return 0, &LockedError{}
		}
	}
	if !ok {
		return 0, nil
	}
	return held, nil
}

// takeOver creates .sftpx/lock.takeover exclusively. A takeover file older than staleGrace is left by a crash.
func takeOver(root string) (func(), error) {
	path := filepath.Join(root, ".sftpx", "lock.takeover")
	for attempt := 0; attempt < 2; attempt++ {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			f.Close()
			return func() { os.Remove(path) }, nil
		}
		if !os.IsExist(err) {
			return nil, err
		}
		info, serr := os.Stat(path)
		if serr != nil || time.Since(info.ModTime()) < staleGrace {
			return nil, errors.New("another watch is taking over the lock")
		}
		os.Remove(path)
	}
	return nil, errors.New("another watch is taking over the lock")
}

// writeLock writes lock/pidstart before lock/pid, so a reader that sees the pid also sees the start token of that
// process (LockStart).
func writeLock(dir string, pid, removed int) (*Lock, error) {
	if tok, ok := StartToken(pid); ok {
		os.WriteFile(filepath.Join(dir, "pidstart"), []byte(tok+"\n"), 0o644)
	}
	tmp, err := os.CreateTemp(dir, "pid-*.tmp")
	if err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	_, werr := tmp.WriteString(strconv.Itoa(pid) + "\n")
	cerr := tmp.Close()
	if werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmp.Name(), filepath.Join(dir, "pid"))
	}
	if werr != nil {
		os.RemoveAll(dir)
		return nil, werr
	}
	return &Lock{dir: dir, Removed: removed}, nil
}

func (l *Lock) Release() error {
	return os.RemoveAll(l.dir)
}

// ReadLock returns the pid in the lock folder; ok is false when the pid file is missing or unreadable.
func ReadLock(root string) (pid int, ok bool) {
	data, err := os.ReadFile(filepath.Join(lockDir(root), "pid"))
	if err != nil {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

// LockStart is the start token (StartToken) of the process that took the lock; ok is false for a lock without one
// (written by an older build, or by hand).
func LockStart(root string) (token string, ok bool) {
	data, err := os.ReadFile(filepath.Join(lockDir(root), "pidstart"))
	token = strings.TrimSpace(string(data))
	return token, err == nil && token != ""
}

func RequestStop(root string) error {
	f, err := os.Create(filepath.Join(lockDir(root), "stop"))
	if err != nil {
		return err
	}
	return f.Close()
}

func StopRequested(root string) bool {
	_, err := os.Stat(filepath.Join(lockDir(root), "stop"))
	return err == nil
}

// LockPath is the path of a file inside the lock folder (state.json, stop).
func LockPath(root, name string) string {
	return filepath.Join(lockDir(root), name)
}

// RemoveLock deletes the lock folder (a stopped or stale watch). Missing is not an error.
func RemoveLock(root string) error {
	return removeAll(lockDir(root))
}

// RemoveDeadLock deletes the lock folder only while it still names pid and pid is not alive. It holds the takeover
// file like Acquire, so a watch that replaces the stale lock at the same moment keeps its new lock. removed is false
// when the lock changed, is busy or is live.
func RemoveDeadLock(root string, pid int, alive func(pid int) bool) (removed bool, err error) {
	release, err := takeOver(root)
	if err != nil {
		return false, nil
	}
	defer release()
	held, ok := ReadLock(root)
	if !ok || held != pid || alive(pid) {
		return false, nil
	}
	if err := retryBriefly(func() error { return removeAll(lockDir(root)) }); err != nil {
		return false, err
	}
	return true, nil
}
