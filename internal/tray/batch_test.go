package tray

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
)

func TestRunBatchKeepsOrderAndLimit(t *testing.T) {
	var running, peak int32
	var mu sync.Mutex
	paths := make([]string, 10)
	for i := range paths {
		paths[i] = fmt.Sprint("p", i)
	}
	results := runBatch(paths, 4, func(p string) Result {
		n := atomic.AddInt32(&running, 1)
		mu.Lock()
		if n > peak {
			peak = n
		}
		mu.Unlock()
		atomic.AddInt32(&running, -1)
		return Result{Path: p, OK: p != "p3"}
	})
	for i, r := range results {
		if r.Path != paths[i] {
			t.Fatalf("result %d is %q", i, r.Path)
		}
		if r.OK != (paths[i] != "p3") {
			t.Fatalf("result %d OK = %v", i, r.OK)
		}
	}
	if peak > 4 {
		t.Fatalf("peak %d above the limit", peak)
	}
}

func TestBusyMarks(t *testing.T) {
	var b busyMarks
	b.set("/a", "starting")
	b.set("/b", "stopping")
	b.clear("/a")
	got := b.snapshot()
	if len(got) != 1 || got["/b"] != "stopping" {
		t.Fatalf("snapshot = %v", got)
	}
}
