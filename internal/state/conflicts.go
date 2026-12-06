package state

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func conflictsPath(root string) string {
	return filepath.Join(root, ".sftpx", "conflicts")
}

// ListConflicts returns the paths of the open conflicts. Each line is "<RFC3339 time> <path>".
func ListConflicts(root string) []string {
	var out []string
	for _, line := range conflictLines(root) {
		if _, path, ok := strings.Cut(line, " "); ok && path != "" {
			out = append(out, path)
		}
	}
	return out
}

// ClearConflicts removes the lines whose path equals one of paths exactly. The file goes when it becomes empty.
func ClearConflicts(root string, paths []string) error {
	lines := conflictLines(root)
	if len(lines) == 0 {
		return nil
	}
	drop := make(map[string]bool, len(paths))
	for _, p := range paths {
		drop[p] = true
	}
	var keep []string
	for _, line := range lines {
		_, path, ok := strings.Cut(line, " ")
		if ok && drop[path] {
			continue
		}
		keep = append(keep, line)
	}
	if len(keep) == len(lines) {
		return nil
	}
	file := conflictsPath(root)
	if len(keep) == 0 {
		err := os.Remove(file)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	return os.WriteFile(file, []byte(strings.Join(keep, "\n")+"\n"), 0o644)
}

func conflictLines(root string) []string {
	data, err := os.ReadFile(conflictsPath(root))
	if err != nil {
		return nil
	}
	var out []string
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) != "" {
			out = append(out, line)
		}
	}
	return out
}

// ErrUnlistable: a path with a line break cannot be one line of .sftpx/conflicts.
var ErrUnlistable = errors.New("path has a line break and cannot be listed in .sftpx/conflicts")

// AddConflict appends "<time> <path>" unless the path is already open.
func AddConflict(root, path string, when time.Time) error {
	if strings.ContainsAny(path, "\r\n") {
		return ErrUnlistable
	}
	for _, p := range ListConflicts(root) {
		if p == path {
			return nil
		}
	}
	if err := os.MkdirAll(filepath.Join(root, ".sftpx"), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(conflictsPath(root), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, werr := f.WriteString(when.Format(time.RFC3339) + " " + path + "\n")
	cerr := f.Close()
	if werr != nil {
		return werr
	}
	return cerr
}
