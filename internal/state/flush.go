package state

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const flushPrefix = "wait-"

// FlushRequest is one lock/wait-<id> file: a running `sftpx wait` asks the watch to send and acknowledge everything.
type FlushRequest struct {
	ID       string
	Modified time.Time
}

// RequestFlush creates the request file of a `wait` and returns its id. The id is unique per process and time.
func RequestFlush(root string, pid int, now time.Time) (string, error) {
	id := fmt.Sprintf("%d-%x", pid, now.UnixNano())
	f, err := os.Create(filepath.Join(lockDir(root), flushPrefix+id))
	if err != nil {
		return "", err
	}
	return id, f.Close()
}

// FlushRequests lists the request files, oldest first.
func FlushRequests(root string) ([]FlushRequest, error) {
	entries, err := os.ReadDir(lockDir(root))
	if err != nil {
		return nil, err
	}
	var out []FlushRequest
	for _, e := range entries {
		id, ok := strings.CutPrefix(e.Name(), flushPrefix)
		if !ok || e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, FlushRequest{ID: id, Modified: info.ModTime()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Modified.Before(out[j].Modified) })
	return out, nil
}

// ClearFlush removes a request file; a file that is already gone is not an error.
func ClearFlush(root, id string) error {
	err := os.Remove(LockPath(root, flushPrefix+id))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
