//go:build darwin

package cli

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"sftpx/internal/tray"
)

func trayDetachedAttr(bool) *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}

// openLogWindow opens Terminal.app with the log viewer; it waits at most 15 s for osascript (the first use may wait
// for the Automation permission).
func openLogWindow(exe, dir string) error {
	var out bytes.Buffer
	cmd := exec.Command("osascript", terminalLogArgs(exe, dir)...)
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			if text := strings.TrimSpace(out.String()); text != "" {
				return fmt.Errorf("%v: %s", err, text)
			}
			return err
		}
		return nil
	case <-time.After(15 * time.Second):
		cmd.Process.Kill()
		return errors.New("Terminal did not answer in 15 s")
	}
}

func traySessionCheck() error {
	return tray.CheckSession(os.Getenv, func() (string, error) {
		out, err := exec.Command("launchctl", "managername").Output()
		return strings.TrimSpace(string(out)), err
	})
}
