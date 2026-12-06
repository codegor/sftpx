//go:build linux

package state

import (
	"os"
	"strconv"
	"strings"
)

// StartToken is the start time of pid in clock ticks since boot (field 22 of /proc/<pid>/stat).
func StartToken(pid int) (string, bool) {
	if pid <= 0 {
		return "", false
	}
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return "", false
	}
	idx := strings.LastIndexByte(string(data), ')')
	if idx < 0 {
		return "", false
	}
	f := strings.Fields(string(data[idx+1:]))
	if len(f) < 20 {
		return "", false
	}
	return f[19], true
}
