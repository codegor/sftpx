package state

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFlushRequestRoundTrip(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".sftpx", "lock"), 0o755); err != nil {
		t.Fatal(err)
	}
	id, err := RequestFlush(root, 42, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	reqs, err := FlushRequests(root)
	if err != nil || len(reqs) != 1 || reqs[0].ID != id {
		t.Fatalf("requests: %+v %v", reqs, err)
	}
	if err := ClearFlush(root, id); err != nil {
		t.Fatal(err)
	}
	if err := ClearFlush(root, id); err != nil {
		t.Fatalf("second clear must not fail: %v", err)
	}
	if reqs, _ := FlushRequests(root); len(reqs) != 0 {
		t.Fatalf("after clear: %+v", reqs)
	}
}

func TestWatchStateNewFieldsRoundTrip(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".sftpx", "lock"), 0o755); err != nil {
		t.Fatal(err)
	}
	in := WatchState{PID: 7, Phase: "list", PhaseN: 4210, BaseSame: 202, BaseOld: 12, Flushed: []string{"7-ab"}}
	if err := WriteWatchState(root, in, time.Now()); err != nil {
		t.Fatal(err)
	}
	out, err := ReadWatchState(root)
	if err != nil || out.Phase != "list" || out.PhaseN != 4210 || out.BaseOld != 12 || len(out.Flushed) != 1 {
		t.Fatalf("round trip: %+v %v", out, err)
	}
}
