//go:build windows

package cli

import (
	"os/exec"
	"syscall"
)

const (
	createNoWindow         = 0x08000000
	createNewProcessGroup  = 0x00000200
	createBreakawayFromJob = 0x01000000
	createNewConsole       = 0x00000010
)

// trayDetachedAttr: no console window, its own process group, and (first try) breakaway from the terminal's job,
// so closing the terminal does not end the tray.
func trayDetachedAttr(breakaway bool) *syscall.SysProcAttr {
	flags := uint32(createNoWindow | createNewProcessGroup)
	if breakaway {
		flags |= createBreakawayFromJob
	}
	return &syscall.SysProcAttr{CreationFlags: flags, HideWindow: true}
}

// openLogWindow runs `sftpx log -f` in the project folder in a new console window (the viewer; the watch goes on).
func openLogWindow(exe, dir string) error {
	cmd := exec.Command(exe, "log", "-f")
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNewConsole}
	return cmd.Start()
}

func traySessionCheck() error {
	return nil
}
