package tests

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// waitExit waits for the watch to end by itself (a signal was sent) and returns its exit code.
func (w *watcher) waitExit(t *testing.T) int {
	t.Helper()
	select {
	case <-w.done:
	case <-time.After(40 * time.Second):
		t.Fatalf("the watch did not stop; output:\n%s", w.text())
	}
	return w.code
}

func watchUpdateIsSent(t *testing.T, mode string) {
	s := newSandbox(t)
	s.initProject(t)
	writeAt(t, filepath.Join(s.proj, "a.txt"), "one")
	expectCode(t, s.run(t, s.proj, "up", "-y"), 0)
	w := startWatch(t, s, map[string]any{"mode": mode})
	w.waitFor(t, "watch sends only new changes")
	writeAt(t, filepath.Join(s.proj, "a.txt"), "version two, longer")
	eventually(t, 30*time.Second, "the update on the server", func() bool {
		return fileText(filepath.Join(s.remote, "a.txt")) == "version two, longer"
	}, w.text)
	if code := w.stop(t); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(fileText(filepath.Join(s.proj, ".sftpx", "log")), "  sent a.txt  19 B") {
		t.Fatal("no sent line for the update")
	}
}

func TestWatchUpdateIsSent(t *testing.T) { watchUpdateIsSent(t, "poll") }

func TestWatchEventsUpdateIsSent(t *testing.T) { watchUpdateIsSent(t, "events") }

// watchSwitches: each of create, update and delete off is logged, not sent, and leaves the server alone.
func watchSwitches(t *testing.T, mode string) {
	t.Run("update off", func(t *testing.T) {
		s := newSandbox(t)
		s.initProject(t)
		writeAt(t, filepath.Join(s.proj, "a.txt"), "one")
		expectCode(t, s.run(t, s.proj, "up", "-y"), 0)
		w := startWatch(t, s, map[string]any{"mode": mode, "update": false})
		w.waitFor(t, "watch sends only new changes")
		writeAt(t, filepath.Join(s.proj, "a.txt"), "version two")
		w.waitFor(t, "skipped update a.txt  (watch.update is off)")
		if got := fileText(filepath.Join(s.remote, "a.txt")); got != "one" {
			t.Fatalf("server file changed to %q", got)
		}
		if code := w.stop(t); code != 0 {
			t.Fatalf("exit %d", code)
		}
	})
	t.Run("create off", func(t *testing.T) {
		s := newSandbox(t)
		s.initProject(t)
		w := startWatch(t, s, map[string]any{"mode": mode, "create": false})
		w.waitFor(t, "watch sends only new changes")
		writeAt(t, filepath.Join(s.proj, "new.txt"), "new")
		w.waitFor(t, "skipped create new.txt  (watch.create is off)")
		if exists(filepath.Join(s.remote, "new.txt")) {
			t.Fatal("a new file was sent with create off")
		}
		if code := w.stop(t); code != 0 {
			t.Fatalf("exit %d", code)
		}
	})
	t.Run("delete off", func(t *testing.T) {
		s := newSandbox(t)
		s.initProject(t)
		writeAt(t, filepath.Join(s.proj, "a.txt"), "one")
		expectCode(t, s.run(t, s.proj, "up", "-y"), 0)
		w := startWatch(t, s, map[string]any{"mode": mode, "delete": false})
		w.waitFor(t, "watch sends only new changes")
		if err := os.Remove(filepath.Join(s.proj, "a.txt")); err != nil {
			t.Fatal(err)
		}
		w.waitFor(t, "skipped delete a.txt  (watch.delete is off)")
		if !exists(filepath.Join(s.remote, "a.txt")) {
			t.Fatal("the server file was deleted with delete off")
		}
		if code := w.stop(t); code != 0 {
			t.Fatalf("exit %d", code)
		}
	})
}

func TestWatchSwitches(t *testing.T) { watchSwitches(t, "poll") }

func TestWatchEventsSwitches(t *testing.T) { watchSwitches(t, "events") }

// TestWatchBatchTiming: nothing is sent before quietMs, and under constant changes maxWaitMs forces a batch.
func TestWatchBatchTiming(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	w := startWatch(t, s, map[string]any{"quietMs": 600, "maxWaitMs": 1500})
	w.waitFor(t, "watch sends only new changes")
	writeAt(t, filepath.Join(s.proj, "q.txt"), "q")
	began := time.Now()
	for time.Since(began) < 500*time.Millisecond {
		if strings.Contains(w.text(), "batch 1:") {
			t.Fatalf("a batch started %s after a single change, before quietMs", time.Since(began))
		}
		time.Sleep(20 * time.Millisecond)
	}
	w.waitFor(t, "batch 1 done")

	seenBeforeEnd := false
	for i := 0; i < 40; i++ {
		writeAt(t, filepath.Join(s.proj, fmt.Sprintf("m%02d.txt", i)), "x")
		time.Sleep(100 * time.Millisecond)
		if i < 39 && strings.Contains(w.text(), "batch 2:") {
			seenBeforeEnd = true
		}
	}
	if !seenBeforeEnd {
		t.Fatalf("no batch started while the changes kept coming (maxWaitMs 1500):\n%s", w.text())
	}
	if code := w.stop(t); code != 0 {
		t.Fatalf("exit %d", code)
	}
}

// TestWatchStableFile: a file that is still being written waits; what reaches the server is always a prefix
// of what the writer wrote, and the final content arrives.
func TestWatchStableFile(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	w := startWatch(t, s, map[string]any{"quietMs": 200, "maxWaitMs": 400})
	w.waitFor(t, "watch sends only new changes")
	f, err := os.Create(filepath.Join(s.proj, "grow.txt"))
	if err != nil {
		t.Fatal(err)
	}
	var written strings.Builder
	for i := 0; i < 15; i++ {
		line := fmt.Sprintf("line %02d\n", i)
		written.WriteString(line)
		if _, err := f.WriteString(line); err != nil {
			t.Fatal(err)
		}
		if got := fileText(filepath.Join(s.remote, "grow.txt")); !strings.HasPrefix(written.String(), got) {
			t.Fatalf("the server holds %q, which the writer never wrote", got)
		}
		time.Sleep(100 * time.Millisecond)
	}
	f.Close()
	eventually(t, 30*time.Second, "the final content on the server", func() bool {
		return fileText(filepath.Join(s.remote, "grow.txt")) == written.String()
	}, w.text)
	if !strings.Contains(w.text(), "waiting: grow.txt is still changing") {
		t.Fatalf("the stable check never saw the file move:\n%s", w.text())
	}
	if code := w.stop(t); code != 0 {
		t.Fatalf("exit %d", code)
	}
}

// TestWatchOneConnection: every batch of one run goes through the same server process.
func TestWatchOneConnection(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("serverPid is an msys pid on Windows, not a Windows pid")
	}
	s := newSandbox(t)
	s.initProject(t)
	w := startWatch(t, s, map[string]any{"quietMs": 300})
	w.waitFor(t, "watch sends only new changes")
	first := 0
	for i := 1; i <= 5; i++ {
		name := fmt.Sprintf("c%d.txt", i)
		writeAt(t, filepath.Join(s.proj, name), name)
		eventually(t, 30*time.Second, name+" on the server", func() bool {
			return fileText(filepath.Join(s.remote, name)) == name
		}, w.text)
		eventually(t, 30*time.Second, fmt.Sprintf("batch %d done and idle", i), func() bool {
			st := readWatchState(s)
			return st.Batches == i && st.Idle && st.ServerPID != 0
		}, w.text)
		if i == 1 {
			first = readWatchState(s).ServerPID
		}
		time.Sleep(600 * time.Millisecond)
	}
	if st := readWatchState(s); st.Batches != 5 || st.ServerPID != first {
		t.Fatalf("batches %d, server pid %d (first %d): the batches did not share one connection", st.Batches, st.ServerPID, first)
	}
	if code := w.stop(t); code != 0 {
		t.Fatalf("exit %d", code)
	}
}

// TestWatchReconnect: the server process dies; the watch says so, redials, and the next file arrives.
func TestWatchReconnect(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("serverPid is an msys pid on Windows, so it cannot be killed from here")
	}
	s := newSandbox(t)
	s.initProject(t)
	w := startWatch(t, s, nil)
	w.waitFor(t, "watch sends only new changes")
	var pid int
	eventually(t, 30*time.Second, "the server pid in the state file", func() bool {
		pid = readWatchState(s).ServerPID
		return pid != 0
	}, w.text)
	if err := killPID(pid); err != nil {
		t.Fatal(err)
	}
	w.waitFor(t, "! CONNECTION LOST")
	writeAt(t, filepath.Join(s.proj, "after.txt"), "after the loss")
	eventually(t, 40*time.Second, "the file after the reconnect", func() bool {
		return fileText(filepath.Join(s.remote, "after.txt")) == "after the loss"
	}, w.text)
	if !strings.Contains(w.text(), "connected again after") {
		t.Fatalf("no reconnect line:\n%s", w.text())
	}
	eventually(t, 30*time.Second, "a new server pid in the state file", func() bool {
		now := readWatchState(s).ServerPID
		return now != 0 && now != pid
	}, w.text)
	if code := w.stop(t); code != 0 {
		t.Fatalf("exit %d", code)
	}
}

// TestWatchPermissionProblem: a read-only server file is reported once, the rest keeps flowing, status lists
// the problem, and a new local change retries it.
func TestWatchPermissionProblem(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs Unix permission bits and a user that is not root")
	}
	s := newSandbox(t)
	s.initProject(t)
	writeAt(t, filepath.Join(s.proj, "ro.txt"), "one")
	expectCode(t, s.run(t, s.proj, "up", "-y"), 0)
	if err := os.Chmod(filepath.Join(s.remote, "ro.txt"), 0o444); err != nil {
		t.Fatal(err)
	}
	w := startWatch(t, s, nil)
	w.waitFor(t, "watch sends only new changes")
	writeAt(t, filepath.Join(s.proj, "ro.txt"), "two!")
	writeAt(t, filepath.Join(s.proj, "ok1.txt"), "1")
	w.waitFor(t, "! PERMISSION ro.txt")
	eventually(t, 30*time.Second, "the other file of the batch", func() bool {
		return fileText(filepath.Join(s.remote, "ok1.txt")) == "1"
	}, w.text)
	for _, n := range []string{"ok2.txt", "ok3.txt"} {
		writeAt(t, filepath.Join(s.proj, n), n)
		eventually(t, 30*time.Second, n+" on the server", func() bool {
			return fileText(filepath.Join(s.remote, n)) == n
		}, w.text)
	}
	if n := strings.Count(w.text(), "! PERMISSION ro.txt"); n != 1 {
		t.Fatalf("the permission line was printed %d times, want once:\n%s", n, w.text())
	}
	if got := fileText(filepath.Join(s.remote, "ro.txt")); got != "one" {
		t.Fatalf("the read-only server file changed to %q", got)
	}
	j := s.run(t, s.proj, "status", "--json")
	expectCode(t, j, 0)
	var doc struct {
		WatchInfo struct {
			Problems []struct {
				Path string `json:"path"`
				Kind string `json:"kind"`
			} `json:"problems"`
		} `json:"watchInfo"`
	}
	if err := json.Unmarshal([]byte(j.out), &doc); err != nil {
		t.Fatal(err)
	}
	if p := doc.WatchInfo.Problems; len(p) != 1 || p[0].Path != "ro.txt" || p[0].Kind != "permission" {
		t.Fatalf("status problems = %+v", p)
	}
	writeAt(t, filepath.Join(s.proj, "ro.txt"), "three!!")
	eventually(t, 30*time.Second, "the retry reports the problem again", func() bool {
		return strings.Count(w.text(), "! PERMISSION ro.txt") == 2
	}, w.text)
	if code := w.stop(t); code != 0 {
		t.Fatalf("exit %d", code)
	}
}

// TestWatchTwoProjects: two watches at once, each with its own lock, each syncing only its own folder.
func TestWatchTwoProjects(t *testing.T) {
	s1, s2 := newSandbox(t), newSandbox(t)
	s1.initProject(t)
	s2.initProject(t)
	w1 := startWatch(t, s1, nil)
	w2 := startWatch(t, s2, nil)
	w1.waitFor(t, "watch sends only new changes")
	w2.waitFor(t, "watch sends only new changes")
	writeAt(t, filepath.Join(s1.proj, "one.txt"), "one")
	writeAt(t, filepath.Join(s2.proj, "two.txt"), "two")
	eventually(t, 30*time.Second, "each file in its own server folder", func() bool {
		return fileText(filepath.Join(s1.remote, "one.txt")) == "one" && fileText(filepath.Join(s2.remote, "two.txt")) == "two"
	}, func() string { return w1.text() + "\n---\n" + w2.text() })
	if exists(filepath.Join(s1.remote, "two.txt")) || exists(filepath.Join(s2.remote, "one.txt")) {
		t.Fatal("a file reached the other project's server folder")
	}
	pid1 := strings.TrimSpace(fileText(filepath.Join(s1.proj, ".sftpx", "lock", "pid")))
	pid2 := strings.TrimSpace(fileText(filepath.Join(s2.proj, ".sftpx", "lock", "pid")))
	if pid1 == "" || pid2 == "" || pid1 == pid2 {
		t.Fatalf("lock pids %q and %q: each watch needs its own lock", pid1, pid2)
	}
	for i, w := range []*watcher{w1, w2} {
		if code := w.stop(t); code != 0 {
			t.Fatalf("watch %d: exit %d", i+1, code)
		}
	}
	if exists(filepath.Join(s1.proj, ".sftpx", "lock")) || exists(filepath.Join(s2.proj, ".sftpx", "lock")) {
		t.Fatal("a lock folder is left after the stop")
	}
}

// watchLargeBurst: 300 files arrive in few batches; deleting all of them is far over deleteMax and, refused,
// leaves every file on the server.
func watchLargeBurst(t *testing.T, mode string) {
	s := newSandbox(t)
	s.initProject(t)
	w := startWatch(t, s, map[string]any{"mode": mode, "deleteMax": 20, "maxWaitMs": 20000}, "SFTPX_TEST_DELETE_ANSWER=no")
	w.waitFor(t, "watch sends only new changes")
	const n = 300
	for i := 0; i < n; i++ {
		writeAt(t, filepath.Join(s.proj, "burst", fmt.Sprintf("f%03d.txt", i)), "x")
	}
	count := func() int {
		entries, _ := os.ReadDir(filepath.Join(s.remote, "burst"))
		return len(entries)
	}
	eventually(t, 60*time.Second, "all 300 files on the server", func() bool { return count() == n }, w.text)
	eventually(t, 30*time.Second, "the watch is idle", func() bool {
		st := readWatchState(s)
		return st.Idle && st.Pending == 0
	}, w.text)
	if st := readWatchState(s); st.Batches > 20 {
		t.Errorf("%d batches for one burst", st.Batches)
	}
	if err := os.RemoveAll(filepath.Join(s.proj, "burst")); err != nil {
		t.Fatal(err)
	}
	w.waitFor(t, "deletes refused: 300 file(s)")
	if got := count(); got != n {
		t.Fatalf("%d files left on the server after the refusal, want %d", got, n)
	}
	if code := w.stop(t); code != 0 {
		t.Fatalf("exit %d", code)
	}
}

func TestWatchLargeBurst(t *testing.T) { watchLargeBurst(t, "poll") }

func TestWatchEventsLargeBurst(t *testing.T) { watchLargeBurst(t, "events") }

// TestWatchSignalStop: Ctrl+C (SIGINT, or CTRL_BREAK on Windows) stops the watch cleanly, and the batch in
// progress is finished first.
func TestWatchSignalStop(t *testing.T) {
	t.Run("idle", func(t *testing.T) {
		s := newSandbox(t)
		s.initProject(t)
		w := startWatch(t, s, nil)
		w.waitFor(t, "watch sends only new changes")
		w.stopSignal(t)
		if code := w.waitExit(t); code != 0 {
			t.Fatalf("exit %d; stderr:\n%s", code, w.errb.String())
		}
		if exists(filepath.Join(s.proj, ".sftpx", "lock")) {
			t.Fatal("the lock folder is still there after the signal")
		}
		if !strings.Contains(w.out.String(), "stopped: ") {
			t.Fatalf("no stopped line:\n%s", w.out.String())
		}
	})
	t.Run("during a batch", func(t *testing.T) {
		s := newSandbox(t)
		s.initProject(t)
		w := startWatch(t, s, nil)
		w.waitFor(t, "watch sends only new changes")
		big := bytes.Repeat([]byte("0123456789abcdef"), 20<<16)
		if err := os.WriteFile(filepath.Join(s.proj, "big.bin"), big, 0o644); err != nil {
			t.Fatal(err)
		}
		w.waitFor(t, "batch 1: sending 1 file(s)")
		w.stopSignal(t)
		if code := w.waitExit(t); code != 0 {
			t.Fatalf("exit %d; output:\n%s", code, w.text())
		}
		got, err := os.ReadFile(filepath.Join(s.remote, "big.bin"))
		if err != nil || !bytes.Equal(got, big) {
			t.Fatalf("the server file is not complete after the stop: %d bytes, error %v", len(got), err)
		}
	})
}

// TestWatchWithoutConfigAndWithVscodeConfigOnly: no config is a usage error; a project that has only
// .vscode/sftp.json works and gets its .sftpx folder with a .gitignore.
func TestWatchWithoutConfigAndWithVscodeConfigOnly(t *testing.T) {
	s := newSandbox(t)
	r := s.run(t, s.proj, "watch")
	expectCode(t, r, 2)
	if !strings.Contains(r.err, "sftpx") || r.out != "" {
		t.Fatalf("no config: out %q, err %q", r.out, r.err)
	}
	cfg, err := json.Marshal(map[string]any{"host": "srv", "remotePath": s.remote})
	if err != nil {
		t.Fatal(err)
	}
	writeAt(t, filepath.Join(s.proj, ".vscode", "sftp.json"), string(cfg))
	w := startWatchProc(t, s)
	w.waitFor(t, "watch sends only new changes")
	writeAt(t, filepath.Join(s.proj, "v.txt"), "vscode")
	eventually(t, 30*time.Second, "the file on the server", func() bool {
		return fileText(filepath.Join(s.remote, "v.txt")) == "vscode"
	}, w.text)
	if code := w.stop(t); code != 0 {
		t.Fatalf("exit %d; stderr:\n%s", code, w.errb.String())
	}
	if !exists(filepath.Join(s.proj, ".sftpx")) || !exists(filepath.Join(s.proj, ".sftpx", ".gitignore")) {
		t.Fatal("the watch did not create .sftpx and its .gitignore")
	}
}
