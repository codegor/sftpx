//go:build windows

package tests

import (
	"errors"
	"os/exec"
	"syscall"
	"testing"
)

var procGenerateConsoleCtrlEvent = syscall.NewLazyDLL("kernel32.dll").NewProc("GenerateConsoleCtrlEvent")

const ctrlBreakEvent = 1

// The watch gets its own process group, so CTRL_BREAK reaches it and not the test process.
func setProcAttr(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}

// stopSignal sends CTRL_BREAK_EVENT to the watch. A test run without a console cannot do that: the test skips.
func (w *watcher) stopSignal(t *testing.T) {
	t.Helper()
	r, _, err := procGenerateConsoleCtrlEvent.Call(ctrlBreakEvent, uintptr(w.cmd.Process.Pid))
	if r == 0 {
		t.Skipf("this test run has no console to send CTRL_BREAK_EVENT through: %v", err)
	}
}

func killPID(pid int) error {
	return errors.New("killing a server pid is not supported on Windows")
}

func processAlive(pid int) bool {
	h, err := syscall.OpenProcess(0x1000, false, uint32(pid))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	var code uint32
	if syscall.GetExitCodeProcess(h, &code) != nil {
		return false
	}
	return code == 259
}
