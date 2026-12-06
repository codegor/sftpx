//go:build !windows

package state

import (
	"errors"
	"syscall"
)

// PidAlive: EPERM means the process exists but belongs to someone else.
func PidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
