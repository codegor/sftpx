//go:build linux

package proj

import (
	"os"
	"strconv"
	"strings"
)

// processDir is the working folder of pid; ok is false when another user's process hides it.
func processDir(pid int) (string, bool) {
	dir, err := os.Readlink("/proc/" + strconv.Itoa(pid) + "/cwd")
	return dir, err == nil
}

// runsSftpx: the program file of pid is sftpx. /proc/<pid>/exe cannot be read for another user's process; comm
// (the first 15 bytes of the name) can.
func runsSftpx(pid int) bool {
	dir := "/proc/" + strconv.Itoa(pid)
	if exe, err := os.Readlink(dir + "/exe"); err == nil {
		return sftpxImage(strings.TrimSuffix(exe, " (deleted)"))
	}
	comm, err := os.ReadFile(dir + "/comm")
	return err == nil && sftpxImage(strings.TrimSpace(string(comm)))
}
