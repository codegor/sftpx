//go:build windows

package proj

import "syscall"

const (
	createNoWindow         = 0x08000000
	createNewProcessGroup  = 0x00000200
	createBreakawayFromJob = 0x01000000
)

// detachedAttr: no console window (the children inherit the hidden console), its own process group, and optionally
// breakaway from the terminal's job, so closing the terminal does not end the watch.
func detachedAttr(breakaway bool) *syscall.SysProcAttr {
	flags := uint32(createNoWindow | createNewProcessGroup)
	if breakaway {
		flags |= createBreakawayFromJob
	}
	return &syscall.SysProcAttr{CreationFlags: flags, HideWindow: true}
}
