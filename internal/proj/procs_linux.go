//go:build linux

package proj

import (
	"os"
	"strconv"
	"strings"
)

// snapshot reads every process from /proc: pid, parent pid and session id.
func snapshot() ([]procRow, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	var rows []procRow
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		data, err := os.ReadFile("/proc/" + e.Name() + "/stat")
		if err != nil {
			continue
		}
		// The command name is in parentheses and may hold spaces; the fields start after the last ")".
		idx := strings.LastIndexByte(string(data), ')')
		if idx < 0 {
			continue
		}
		f := strings.Fields(string(data[idx+1:]))
		if len(f) < 4 {
			continue
		}
		ppid, _ := strconv.Atoi(f[1])
		sess, _ := strconv.Atoi(f[3])
		rows = append(rows, procRow{pid: pid, ppid: ppid, session: sess})
	}
	return rows, nil
}

// zombie is true for a process that has ended and waits for its parent to read its exit code.
func zombie(pid int) bool {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	idx := strings.LastIndexByte(string(data), ')')
	f := strings.Fields(string(data[idx+1:]))
	return len(f) > 0 && f[0] == "Z"
}
