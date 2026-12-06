//go:build !windows

package proj

import "syscall"

// detachedAttr puts the watch in its own session, so closing the terminal does not reach it.
func detachedAttr(bool) *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}
