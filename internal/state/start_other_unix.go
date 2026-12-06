//go:build unix && !linux

package state

import (
	"os/exec"
	"strconv"
	"strings"
)

// StartToken is the start time of pid as ps prints it.
func StartToken(pid int) (string, bool) {
	if pid <= 0 {
		return "", false
	}
	out, err := exec.Command("ps", "-p", strconv.Itoa(pid), "-o", "lstart=").Output()
	tok := strings.TrimSpace(string(out))
	return tok, err == nil && tok != ""
}
