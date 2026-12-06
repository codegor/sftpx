package proj

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"sftpx/internal/state"
)

// programCopy copies this test binary under another name: a stranger program, or one named like sftpx.
func programCopy(t *testing.T, name string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	data, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func quickStop() StopOptions { return StopOptions{Grace: 300 * time.Millisecond} }

func assertStaleAndSpared(t *testing.T, root string, r StopResult, pid int) {
	t.Helper()
	if r.Err != nil || r.Outcome != OutcomeStale || r.PID != pid {
		t.Fatalf("stop of a lock that names another program: %+v; want stale (pid %d)", r, pid)
	}
	if !(victim{pid: pid}).alive() {
		t.Fatalf("stop killed pid %d, which is not a watch", pid)
	}
	if _, err := os.Stat(state.LockPath(root, "")); !os.IsNotExist(err) {
		t.Fatalf("the stale lock is left: %v", err)
	}
}

func TestStopNeverKillsAStrangerOnAReusedPid(t *testing.T) {
	stranger := startSleeperAs(t, programCopy(t, "stranger"))
	root := projectFolder(t)
	writeLockPID(t, root, stranger.Process.Pid)
	assertStaleAndSpared(t, root, Stop(root, quickStop()), stranger.Process.Pid)
}

func TestStopAllNeverKillsStrangers(t *testing.T) {
	exe := programCopy(t, "stranger")
	var roots []string
	var pids []int
	for i := 0; i < 2; i++ {
		p := startSleeperAs(t, exe).Process.Pid
		root := projectFolder(t)
		writeLockPID(t, root, p)
		roots, pids = append(roots, root), append(pids, p)
	}
	for i, r := range StopMany(roots, quickStop()) {
		assertStaleAndSpared(t, roots[i], r, pids[i])
	}
}

func TestStopStartTokenOfAnotherProcessIsStale(t *testing.T) {
	named := startSleeperAs(t, programCopy(t, "sftpx"))
	root := projectFolder(t)
	writeLockPID(t, root, named.Process.Pid)
	tok, ok := state.StartToken(os.Getpid())
	if !ok {
		t.Fatal("no start token of this process")
	}
	if err := os.WriteFile(state.LockPath(root, "pidstart"), []byte(tok+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	assertStaleAndSpared(t, root, Stop(root, quickStop()), named.Process.Pid)
}

func assertKilled(t *testing.T, root string, r StopResult, pid int) {
	t.Helper()
	if r.Err != nil || r.Outcome != OutcomeKilled || r.PID != pid {
		t.Fatalf("stop of a watch that ignores the stop file: %+v; want killed (pid %d)", r, pid)
	}
	if (victim{pid: pid}).alive() {
		t.Fatalf("the watch pid %d still runs", pid)
	}
	if _, err := os.Stat(state.LockPath(root, "")); !os.IsNotExist(err) {
		t.Fatalf("the lock of the killed watch is left: %v", err)
	}
}

func TestStopKillsTheWatchThatTookTheLock(t *testing.T) {
	watch := startSleeperAs(t, programCopy(t, "renamed"))
	root := t.TempDir()
	if _, err := state.Acquire(root, watch.Process.Pid, state.PidAlive); err != nil {
		t.Fatal(err)
	}
	if _, ok := state.LockStart(root); !ok {
		t.Fatal("Acquire wrote no start token")
	}
	assertKilled(t, root, Stop(root, quickStop()), watch.Process.Pid)
}

func TestStopSparesAnOlderLockWhoseStateNamesAnotherPid(t *testing.T) {
	named := startSleeperAs(t, programCopy(t, "sftpx"))
	root := projectFolder(t)
	writeLockPID(t, root, named.Process.Pid)
	if err := state.WriteWatchState(root, state.WatchState{PID: named.Process.Pid + 1}, time.Now()); err != nil {
		t.Fatal(err)
	}
	assertStaleAndSpared(t, root, Stop(root, quickStop()), named.Process.Pid)
}

func TestStopKillsAWatchOfAnOlderLockByItsName(t *testing.T) {
	root := projectFolder(t)
	watch := startSleeperIn(t, programCopy(t, "sftpx"), root)
	writeLockPID(t, root, watch.Process.Pid)
	assertKilled(t, root, Stop(root, quickStop()), watch.Process.Pid)
}

func TestStopSparesAnOlderLockWhoseSftpxRunsInAnotherFolder(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the working folder of a process is only read on linux")
	}
	other := startSleeperIn(t, programCopy(t, "sftpx"), t.TempDir())
	root := projectFolder(t)
	writeLockPID(t, root, other.Process.Pid)
	assertStaleAndSpared(t, root, Stop(root, quickStop()), other.Process.Pid)
}

func TestStopKillsAWatchOfAnOlderLockStartedInASubfolder(t *testing.T) {
	root := projectFolder(t)
	sub := filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	watch := startSleeperIn(t, programCopy(t, "sftpx"), sub)
	writeLockPID(t, root, watch.Process.Pid)
	assertKilled(t, root, Stop(root, quickStop()), watch.Process.Pid)
}

func TestStopSparesAnOlderLockOfANestedProjectsWatch(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the working folder of a process is only read on linux")
	}
	root := projectFolder(t)
	nested := filepath.Join(root, "nested")
	if err := os.MkdirAll(filepath.Join(nested, ".sftpx"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nested, ".sftpx", "config.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	other := startSleeperIn(t, programCopy(t, "sftpx"), nested)
	writeLockPID(t, root, other.Process.Pid)
	assertStaleAndSpared(t, root, Stop(root, quickStop()), other.Process.Pid)
}
