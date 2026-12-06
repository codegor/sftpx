//go:build !windows

package transport

import (
	"os/exec"
	"syscall"
)

// detach gives the child its own process group, so Ctrl+C in the terminal does not reach it.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}
