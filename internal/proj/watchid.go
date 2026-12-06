package proj

import (
	"os"
	"path/filepath"
	"strings"

	"sftpx/internal/config"
	"sftpx/internal/state"
)

// isWatch is true only when pid is the live watch that took the lock of root. A lock left by a crash, a
// Task-Manager kill or a reboot can name a pid that the OS has since given to another program (Windows reuses pids
// quickly); stop must treat such a lock as stale and never kill that program.
func isWatch(root string, pid int) bool {
	if !state.PidAlive(pid) || zombie(pid) {
		return false
	}
	if want, ok := state.LockStart(root); ok {
		if got, ok := state.StartToken(pid); ok {
			return got == want
		}
	}
	if dir, ok := processDir(pid); ok && !sameFolder(dir, root) {
		return false
	}
	if ws, err := state.ReadWatchState(root); err == nil && ws.PID != pid {
		return false
	}
	return runsSftpx(pid)
}

// sameFolder: a lock without a start token must name a process that works in this root or below it (a watch
// started by start.go runs in the root, a foreground watch may run in a subfolder). A folder below the root that has
// its own config is another project, so its process is never this root's watch.
func sameFolder(dir, root string) bool {
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	rel, err := filepath.Rel(root, dir)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	if rel == "." {
		return true
	}
	cur := root
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		cur = filepath.Join(cur, part)
		if _, err := os.Stat(filepath.Join(cur, config.RelConfig)); err == nil {
			return false
		}
	}
	return true
}

// sftpxImage: the program file of a watch is sftpx, or has the name of the running program (a renamed copy).
func sftpxImage(path string) bool {
	name := filepath.Base(path)
	if strings.EqualFold(name, "sftpx") || strings.EqualFold(name, "sftpx.exe") {
		return true
	}
	exe, err := os.Executable()
	return err == nil && strings.EqualFold(name, filepath.Base(exe))
}
