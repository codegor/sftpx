//go:build darwin

package tray

import (
	"errors"
	"os"
	"path/filepath"
	"time"
)

// Run is the menu-bar tray of part 7. It returns ErrAlreadyRunning, or an error before the run loop starts; once
// [NSApp run] is running, the process ends through Quit.
func Run(c Config) error {
	if err := loadRuntime(); err != nil {
		return err
	}
	if !onMainThread() {
		return errors.New("the tray did not get the main thread (internal error)")
	}
	if c.Logf == nil {
		c.Logf = Logf
	}
	release, err := Acquire(c.ID)
	if err != nil {
		return err
	}
	defer release()
	if err := RotateLog(); err != nil {
		c.Logf("log rotation: %v", err)
	}
	if err := WritePid(c.ID, os.Getpid()); err != nil {
		c.Logf("pid file: %v", err)
	}
	RemoveErr()
	return runApp(c)
}

// Acquire is the single instance: an exclusive flock (part 7, 6.1). The lock is released by the kernel at process end.
func Acquire(id string) (func(), error) {
	path, err := lockPath(id)
	if err != nil {
		return nil, err
	}
	return acquireFile(path, 5, 50*time.Millisecond)
}

// Exists reports whether a tray holds the lock.
func Exists(id string) bool {
	path, err := lockPath(id)
	return err == nil && heldFile(path)
}

func lockPath(id string) (string, error) {
	d, err := dir()
	if err != nil {
		return "", err
	}
	name := "tray.lock"
	if id != "" {
		name = "tray-" + id + ".lock"
	}
	return filepath.Join(d, name), nil
}

// The registry and the autostart of Windows have no macOS form here: the LaunchAgent is written by the cli (tray_agent.go).
func Current(key, name string) (string, bool, error) { return "", false, ErrUnsupported }

func Install(key, name, data string) (string, string, error) { return "", "", ErrUnsupported }

func Uninstall(key, name string) (bool, error) { return false, ErrUnsupported }

func SwitchedOff(name string) bool { return false }
