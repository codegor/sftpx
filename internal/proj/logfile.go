package proj

import (
	"bufio"
	"io"
	"path/filepath"
	"strings"
)

// LogPath is the current log of a project (log.1, the rotated one, is never shown).
func LogPath(root string) string {
	return filepath.Join(root, ".sftpx", "log")
}

// TailLog returns the last n lines of the project's log, oldest first. A missing log is an empty list.
func TailLog(root string, n int) []string {
	f, err := OpenShared(LogPath(root))
	if err != nil {
		return []string{}
	}
	defer f.Close()
	var lines []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		lines = append(lines, sc.Text())
		if len(lines) > n {
			lines = lines[1:]
		}
	}
	if lines == nil {
		return []string{}
	}
	return lines
}

// SplitComplete splits data into complete lines and returns the bytes after the last newline (a partial line).
func SplitComplete(data []byte) (lines []string, rest []byte) {
	idx := strings.LastIndexByte(string(data), '\n')
	if idx < 0 {
		return nil, data
	}
	for _, l := range strings.Split(string(data[:idx]), "\n") {
		lines = append(lines, strings.TrimSuffix(l, "\r"))
	}
	return lines, data[idx+1:]
}

// ReadFrom reads the file from offset to its current end.
func ReadFrom(path string, offset int64) ([]byte, int64, error) {
	f, err := OpenShared(path)
	if err != nil {
		return nil, offset, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, offset, err
	}
	if info.Size() < offset {
		offset = 0
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil, offset, err
	}
	data, err := io.ReadAll(f)
	return data, offset + int64(len(data)), err
}
