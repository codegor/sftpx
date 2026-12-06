//go:build !windows

package tests

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
)

func setProcAttr(cmd *exec.Cmd) {}

// stopSignal is Ctrl+C for the watch: SIGINT to the process.
func (w *watcher) stopSignal(t *testing.T) {
	t.Helper()
	if err := w.cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
}

func killPID(pid int) error {
	return syscall.Kill(pid, syscall.SIGKILL)
}

// processAlive: a zombie (ended, not yet reaped by its new parent) counts as gone.
func processAlive(pid int) bool {
	if pid <= 0 || syscall.Kill(pid, 0) != nil {
		return false
	}
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return true
	}
	s := string(data)
	if i := strings.LastIndexByte(s, ')'); i >= 0 && len(s) > i+2 {
		return s[i+2] != 'Z'
	}
	return true
}
