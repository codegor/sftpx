//go:build unix && !linux

package proj

import (
	"os/exec"
	"strconv"
	"strings"
)

// snapshot uses ps. Without a session id (BSD ps prints a pointer), only the parent chain is followed.
func snapshot() ([]procRow, error) {
	out, err := exec.Command("ps", "-A", "-o", "pid=", "-o", "ppid=").Output()
	if err != nil {
		return nil, err
	}
	var rows []procRow
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		pid, _ := strconv.Atoi(f[0])
		ppid, _ := strconv.Atoi(f[1])
		rows = append(rows, procRow{pid: pid, ppid: ppid})
	}
	return rows, nil
}

func zombie(int) bool { return false }
