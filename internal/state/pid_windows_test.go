//go:build windows

package state

import (
	"os"
	"os/exec"
	"testing"
)

// TestWindowsPidAlive: OpenProcess plus GetExitCodeProcess tells a running process from a finished one.
func TestWindowsPidAlive(t *testing.T) {
	if !PidAlive(os.Getpid()) {
		t.Fatal("own pid is not alive")
	}
	cmd := exec.Command("cmd", "/c", "exit", "0")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if PidAlive(cmd.Process.Pid) {
		t.Fatalf("pid %d of a finished child is alive", cmd.Process.Pid)
	}
	running := exec.Command("cmd", "/c", "ping -n 30 127.0.0.1 > nul")
	if err := running.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		running.Process.Kill()
		running.Wait()
	}()
	if !PidAlive(running.Process.Pid) {
		t.Fatal("a running child is reported as not alive")
	}
}
