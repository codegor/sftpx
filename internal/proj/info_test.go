package proj

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sftpx/internal/registry"
	"sftpx/internal/state"
)

func projectFolder(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".sftpx", "lock"), 0o755); err != nil {
		t.Fatal(err)
	}
	return root
}

func writeLockPID(t *testing.T, root string, pid int) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, ".sftpx", "lock", "pid"), []byte(fmt.Sprint(pid)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func hasIssue(in Info, text string) bool {
	return strings.Contains(strings.Join(in.Issues, ";"), text)
}

func TestInspectStates(t *testing.T) {
	now := time.Now()
	gone := filepath.Join(t.TempDir(), "gone")
	if in := Inspect(registry.Project{Name: "a", Path: gone}, now, false); in.State != "missing" || !hasIssue(in, "folder not found") {
		t.Fatalf("missing folder: %+v", in)
	}

	root := projectFolder(t)
	if in := Inspect(registry.Project{Name: "b", Path: root}, now, false); in.State != "stopped" || in.PID != 0 {
		t.Fatalf("no lock is stopped: %+v", in)
	}

	writeLockPID(t, root, 1<<30)
	if in := Inspect(registry.Project{Name: "c", Path: root}, now, false); in.State != "stopped" || !hasIssue(in, "ended without stopping") {
		t.Fatalf("dead pid: %+v", in)
	}

	writeLockPID(t, root, os.Getpid())
	if in := Inspect(registry.Project{Name: "d", Path: root}, now, false); in.State != "starting" {
		t.Fatalf("live pid without a state file is starting: %+v", in)
	}

	ws := state.WatchState{PID: os.Getpid(), Mode: "events", Connection: "connected", Phase: "list", PhaseN: 4210}
	if err := state.WriteWatchState(root, ws, now); err != nil {
		t.Fatal(err)
	}
	if in := Inspect(registry.Project{Name: "e", Path: root}, now, false); in.State != "starting" || in.StateNote != "list, 4210" {
		t.Fatalf("starting phase: %+v", in)
	}

	ws.Phase, ws.PhaseN, ws.Pending = "", 0, 2
	if err := state.WriteWatchState(root, ws, now); err != nil {
		t.Fatal(err)
	}
	if in := Inspect(registry.Project{Name: "f", Path: root}, now, false); in.State != "running" || in.Pending != 2 {
		t.Fatalf("running: %+v", in)
	}

	if err := state.WriteWatchState(root, ws, now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if in := Inspect(registry.Project{Name: "g", Path: root}, now, false); in.State != "problem" || !hasIssue(in, "silent for") {
		t.Fatalf("a state older than 30 s is a problem: %+v", in)
	}
}

func TestSummaryCounts(t *testing.T) {
	c := Summarise([]Info{{State: "running"}, {State: "stopped"}, {State: "problem"}, {State: "missing"}})
	if c.Total != 4 || c.Running != 1 || c.Stopped != 1 || c.Problem != 1 || c.Missing != 1 {
		t.Fatalf("counts: %+v", c)
	}
}

func TestTailLogAndSplit(t *testing.T) {
	root := projectFolder(t)
	if got := TailLog(root, 3); len(got) != 0 {
		t.Fatalf("no log: %v", got)
	}
	if err := os.WriteFile(LogPath(root), []byte("one\ntwo\nthree\nfour\npartial"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := TailLog(root, 2); len(got) != 2 || got[0] != "four" || got[1] != "partial" {
		t.Fatalf("tail: %q", got)
	}
	lines, rest := SplitComplete([]byte("a\nb\nc"))
	if len(lines) != 2 || lines[0] != "a" || lines[1] != "b" || string(rest) != "c" {
		t.Fatalf("split: %q %q", lines, rest)
	}
}
