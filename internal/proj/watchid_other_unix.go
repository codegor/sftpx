//go:build unix && !linux

package proj

import (
	"os/exec"
	"strconv"
	"strings"
)

func processDir(int) (string, bool) { return "", false }

// runsSftpx: the program file of pid is sftpx.
func runsSftpx(pid int) bool {
	out, err := exec.Command("ps", "-p", strconv.Itoa(pid), "-o", "comm=").Output()
	return err == nil && sftpxImage(strings.TrimSpace(string(out)))
}
