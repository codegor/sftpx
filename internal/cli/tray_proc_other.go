//go:build !windows && !darwin

package cli

import (
	"syscall"

	"sftpx/internal/tray"
)

func trayDetachedAttr(bool) *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}

func openLogWindow(exe, dir string) error {
	return tray.ErrUnsupported
}

func traySessionCheck() error {
	return nil
}
