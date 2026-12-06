//go:build !windows

package proj

import "syscall"

// ownGroupAttr gives the helper's child its own process group, as the transport does for ssh.
func ownGroupAttr() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setpgid: true} }
