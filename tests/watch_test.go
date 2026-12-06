package tests

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// lockedBuf collects a running watch's output; the test reads it while the process runs.
type lockedBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type watcher struct {
	s    sandbox
	cmd  *exec.Cmd
	out  *lockedBuf
	errb *lockedBuf
	done chan struct{}
	code int
}

// setWatchConfig merges cfg into the "watch" section of .sftpx/config.json.
func setWatchConfig(t *testing.T, s sandbox, cfg map[string]any) {
	t.Helper()
	path := filepath.Join(s.proj, ".sftpx", "config.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	w, _ := doc["watch"].(map[string]any)
	if w == nil {
		w = map[string]any{}
	}
	for k, v := range cfg {
		w[k] = v
	}
	doc["watch"] = w
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, out, 0o644); err != nil {
		t.Fatal(err)
	}
}

// startWatch runs "sftpx watch" in the project with the fake remote and short timings.
func startWatch(t *testing.T, s sandbox, cfg map[string]any, env ...string) *watcher {
	t.Helper()
	base := map[string]any{"mode": "poll", "quietMs": 300, "maxWaitMs": 2000, "pollMs": 100}
	for k, v := range cfg {
		base[k] = v
	}
	setWatchConfig(t, s, base)
	return startWatchProc(t, s, env...)
}

// startWatchProc starts "sftpx watch" as it is, with whatever config the project has.
func startWatchProc(t *testing.T, s sandbox, env ...string) *watcher {
	t.Helper()
	cmd := exec.Command(binPath, "watch")
	cmd.Dir = s.proj
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "SFTPX_FAKE_REMOTE=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "HOME="+s.home, "USERPROFILE="+s.home, "SFTPX_FAKE_REMOTE=1")
	cmd.Env = append(cmd.Env, env...)
	setProcAttr(cmd)
	w := &watcher{s: s, cmd: cmd, out: &lockedBuf{}, errb: &lockedBuf{}, done: make(chan struct{})}
	cmd.Stdout = w.out
	cmd.Stderr = w.errb
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		err := cmd.Wait()
		switch e := err.(type) {
		case nil:
			w.code = 0
		case *exec.ExitError:
			w.code = e.ExitCode()
		default:
			w.code = -1
		}
		close(w.done)
	}()
	t.Cleanup(func() {
		select {
		case <-w.done:
		default:
			cmd.Process.Kill()
		}
	})
	return w
}

// text is what the watch printed so far, on either stream.
func (w *watcher) text() string {
	return w.out.String() + w.errb.String()
}

// waitFor polls until the watch printed substr.
func (w *watcher) waitFor(t *testing.T, substr string) {
	t.Helper()
	eventually(t, 30*time.Second, fmt.Sprintf("the watch prints %q", substr), func() bool {
		return strings.Contains(w.text(), substr)
	}, func() string { return w.text() })
}

// stop asks the watch to end through its stop file (the portable stop of SPEC 10.1) and returns its exit code.
func (w *watcher) stop(t *testing.T) int {
	t.Helper()
	stop := filepath.Join(w.s.proj, ".sftpx", "lock", "stop")
	if err := os.WriteFile(stop, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	select {
	case <-w.done:
	case <-time.After(40 * time.Second):
		t.Fatalf("the watch did not stop; output:\n%s", w.text())
	}
	return w.code
}

func eventually(t *testing.T, limit time.Duration, what string, cond func() bool, detail func() string) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s: %s\n%s", limit, what, detail())
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func writeAt(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fileText is the content of a file, or "" when it does not exist.
func fileText(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(data)
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func TestWatchStartBannerAndStop(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	w := startWatch(t, s, nil)
	w.waitFor(t, "watch sends only new changes")
	out := w.out.String()
	if !strings.Contains(out, "watching: ") || !strings.Contains(out, "mode poll") {
		t.Fatalf("banner:\n%s", out)
	}
	if pid := fileText(filepath.Join(s.proj, ".sftpx", "lock", "pid")); strings.TrimSpace(pid) == "" {
		t.Fatal("no pid in the lock folder while running")
	}
	if code := w.stop(t); code != 0 {
		t.Fatalf("exit %d, want 0; stderr:\n%s", code, w.errb.String())
	}
	if exists(filepath.Join(s.proj, ".sftpx", "lock")) {
		t.Fatal("the lock folder is still there after the stop")
	}
	if !strings.Contains(w.out.String(), "stopped: ") {
		t.Fatalf("no stopped line:\n%s", w.out.String())
	}
}

func watchNewFileIsSent(t *testing.T, mode string) {
	s := newSandbox(t)
	s.initProject(t)
	w := startWatch(t, s, map[string]any{"mode": mode})
	w.waitFor(t, "watch sends only new changes")
	writeAt(t, filepath.Join(s.proj, "a.txt"), "hello")
	writeAt(t, filepath.Join(s.proj, "d1", "d2", "d3", "deep.txt"), "deep")
	eventually(t, 30*time.Second, "both files on the server", func() bool {
		return fileText(filepath.Join(s.remote, "a.txt")) == "hello" &&
			fileText(filepath.Join(s.remote, "d1", "d2", "d3", "deep.txt")) == "deep"
	}, w.text)
	if code := w.stop(t); code != 0 {
		t.Fatalf("exit %d; stderr:\n%s", code, w.errb.String())
	}
	log := fileText(filepath.Join(s.proj, ".sftpx", "log"))
	for _, want := range []string{"  sent a.txt  5 B", "batch 1 done: sent"} {
		if !strings.Contains(log, want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}
	stamp := regexp.MustCompile(`(?m)^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}  `)
	if !stamp.MatchString(log) {
		t.Errorf("log lines have no time stamp:\n%s", log)
	}
}

func TestWatchNewFileIsSent(t *testing.T) {
	watchNewFileIsSent(t, "poll")
}

func TestWatchEventsNewFileIsSent(t *testing.T) {
	watchNewFileIsSent(t, "events")
}

func watchOldDifferencesAreNotSent(t *testing.T, mode string) {
	s := newSandbox(t)
	s.initProject(t)
	writeAt(t, filepath.Join(s.proj, "old.txt"), "before the watch")
	w := startWatch(t, s, map[string]any{"mode": mode})
	w.waitFor(t, "1 old difference is not sent")
	if exists(filepath.Join(s.remote, "old.txt")) {
		t.Fatal("an old local-only file was sent at start")
	}
	if code := w.stop(t); code != 0 {
		t.Fatalf("exit %d", code)
	}
}

func TestWatchOldDifferencesAreNotSent(t *testing.T) {
	watchOldDifferencesAreNotSent(t, "poll")
}

func TestWatchEventsOldDifferencesAreNotSent(t *testing.T) {
	watchOldDifferencesAreNotSent(t, "events")
}

// TestWatchSecondSaveSameSizeIsSent is the echo-guard regression: the second save has the same size and a
// mtime within the tolerance of the first upload, and must still be sent.
func TestWatchSecondSaveSameSizeIsSent(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	w := startWatch(t, s, nil)
	w.waitFor(t, "watch sends only new changes")
	writeAt(t, filepath.Join(s.proj, "a.txt"), "aaaa")
	eventually(t, 30*time.Second, "first version on the server", func() bool {
		return fileText(filepath.Join(s.remote, "a.txt")) == "aaaa"
	}, w.text)
	writeAt(t, filepath.Join(s.proj, "a.txt"), "bbbb")
	eventually(t, 30*time.Second, "second version on the server", func() bool {
		return fileText(filepath.Join(s.remote, "a.txt")) == "bbbb"
	}, w.text)
	if strings.Contains(w.text(), "already on the server") {
		t.Fatalf("the second save was taken for an echo:\n%s", w.text())
	}
	if code := w.stop(t); code != 0 {
		t.Fatalf("exit %d", code)
	}
}

func watchDeleteReachesServer(t *testing.T, mode string) {
	s := newSandbox(t)
	s.initProject(t)
	w := startWatch(t, s, map[string]any{"mode": mode})
	w.waitFor(t, "watch sends only new changes")
	writeAt(t, filepath.Join(s.proj, "gone.txt"), "bye")
	writeAt(t, filepath.Join(s.proj, "sub", "x.txt"), "x")
	eventually(t, 30*time.Second, "files on the server", func() bool {
		return exists(filepath.Join(s.remote, "gone.txt")) && exists(filepath.Join(s.remote, "sub", "x.txt"))
	}, w.text)
	if err := os.RemoveAll(filepath.Join(s.proj, "sub")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(s.proj, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	eventually(t, 30*time.Second, "the deletes reach the server", func() bool {
		return !exists(filepath.Join(s.remote, "gone.txt")) && !exists(filepath.Join(s.remote, "sub"))
	}, w.text)
	if code := w.stop(t); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(fileText(filepath.Join(s.proj, ".sftpx", "log")), "  deleted gone.txt") {
		t.Fatal("no deleted line in the log")
	}
}

func TestWatchDeleteReachesServer(t *testing.T) {
	watchDeleteReachesServer(t, "poll")
}

func TestWatchEventsDeleteReachesServer(t *testing.T) {
	watchDeleteReachesServer(t, "events")
}

// TestWatchDeleteMaxHeld: three deletes over deleteMax 2 wait for the answer; a new file of the same moment is
// still sent. The answer comes from the test hook (yes, no, or a session without a window).
func TestWatchDeleteMaxHeld(t *testing.T) {
	for _, answer := range []string{"yes", "no", "nodesktop"} {
		t.Run(answer, func(t *testing.T) {
			s := newSandbox(t)
			s.initProject(t)
			w := startWatch(t, s, map[string]any{"deleteMax": 2}, "SFTPX_TEST_DELETE_ANSWER="+answer)
			w.waitFor(t, "watch sends only new changes")
			names := []string{"f1.txt", "f2.txt", "f3.txt"}
			for _, n := range names {
				writeAt(t, filepath.Join(s.proj, n), n)
			}
			eventually(t, 30*time.Second, "files on the server", func() bool {
				for _, n := range names {
					if !exists(filepath.Join(s.remote, n)) {
						return false
					}
				}
				return true
			}, w.text)
			for _, n := range names {
				if err := os.Remove(filepath.Join(s.proj, n)); err != nil {
					t.Fatal(err)
				}
			}
			writeAt(t, filepath.Join(s.proj, "new.txt"), "new")
			eventually(t, 30*time.Second, "the new file on the server", func() bool {
				return fileText(filepath.Join(s.remote, "new.txt")) == "new"
			}, w.text)
			switch answer {
			case "yes":
				w.waitFor(t, "deletes confirmed: 3 file(s)")
				for _, n := range names {
					eventually(t, 30*time.Second, n+" is deleted on the server", func() bool {
						return !exists(filepath.Join(s.remote, n))
					}, w.text)
				}
			case "no":
				w.waitFor(t, "deletes refused: 3 file(s)")
			case "nodesktop":
				w.waitFor(t, "! DELETES HELD: 3 file(s) were deleted here but are still on")
				if !strings.Contains(w.errb.String(), "sftpx up --delete") {
					t.Errorf("the held line does not name the command:\n%s", w.errb.String())
				}
			}
			if answer != "yes" {
				for _, n := range names {
					if !exists(filepath.Join(s.remote, n)) {
						t.Errorf("%s was deleted after %s", n, answer)
					}
				}
				writeAt(t, filepath.Join(s.proj, "later.txt"), "later")
				eventually(t, 30*time.Second, "a later change is sent", func() bool {
					return fileText(filepath.Join(s.remote, "later.txt")) == "later"
				}, w.text)
				if n := strings.Count(w.text(), "delete question:"); n != 1 {
					t.Errorf("the question was asked %d times, want once:\n%s", n, w.text())
				}
			}
			if !strings.Contains(w.text(), "delete question: 3 file(s)") {
				t.Errorf("no question line:\n%s", w.text())
			}
			if code := w.stop(t); code != 0 {
				t.Fatalf("exit %d", code)
			}
		})
	}
}

// TestWatchDeletesAtDeleteMaxGoAtOnce: exactly deleteMax deletes are sent without any question.
func TestWatchDeletesAtDeleteMaxGoAtOnce(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	w := startWatch(t, s, map[string]any{"deleteMax": 2}, "SFTPX_TEST_DELETE_ANSWER=no")
	w.waitFor(t, "watch sends only new changes")
	names := []string{"g1.txt", "g2.txt"}
	for _, n := range names {
		writeAt(t, filepath.Join(s.proj, n), n)
	}
	eventually(t, 30*time.Second, "files on the server", func() bool {
		return exists(filepath.Join(s.remote, "g1.txt")) && exists(filepath.Join(s.remote, "g2.txt"))
	}, w.text)
	for _, n := range names {
		if err := os.Remove(filepath.Join(s.proj, n)); err != nil {
			t.Fatal(err)
		}
	}
	eventually(t, 30*time.Second, "both deletes reach the server", func() bool {
		return !exists(filepath.Join(s.remote, "g1.txt")) && !exists(filepath.Join(s.remote, "g2.txt"))
	}, w.text)
	if strings.Contains(w.text(), "delete question") || strings.Contains(w.text(), "deletes refused") {
		t.Fatalf("a question was asked for deleteMax deletes:\n%s", w.text())
	}
	if code := w.stop(t); code != 0 {
		t.Fatalf("exit %d", code)
	}
}

func TestWatchSecondWatcherIsRefused(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	w := startWatch(t, s, nil)
	w.waitFor(t, "watch sends only new changes")
	r := s.run(t, s.proj, "watch")
	expectCode(t, r, 1)
	if !strings.Contains(r.err, "already running (pid ") {
		t.Fatalf("stderr: %s", r.err)
	}
	if code := w.stop(t); code != 0 {
		t.Fatalf("first watch exit %d", code)
	}
}

func TestWatchStaleLockIsReplaced(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	writeAt(t, filepath.Join(s.proj, ".sftpx", "lock", "pid"), "999999\n")
	w := startWatch(t, s, nil)
	w.waitFor(t, "removed a stale lock (pid 999999 is not running)")
	if code := w.stop(t); code != 0 {
		t.Fatalf("exit %d", code)
	}
}

func TestWatchUsage(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	expectCode(t, s.run(t, s.proj, "watch", "--help"), 0)
	expectCode(t, s.run(t, s.proj, "watch", "--json"), 2)
	expectCode(t, s.run(t, s.proj, "watch", "x"), 2)
}

// TestWatchConflictIsHeldUntilForced: a server file changed since the last sync is a conflict, not overwritten.
func TestWatchConflictIsHeldUntilForced(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	writeAt(t, filepath.Join(s.proj, "a.txt"), "one")
	expectCode(t, s.run(t, s.proj, "up", "-y"), 0)
	w := startWatch(t, s, nil)
	w.waitFor(t, "watch sends only new changes")
	writeAt(t, filepath.Join(s.remote, "a.txt"), "server edit")
	writeAt(t, filepath.Join(s.proj, "a.txt"), "local two, longer")
	w.waitFor(t, `! CONFLICT a.txt  server changed since last sync  see: sftpx diff "a.txt"`)
	if got := fileText(filepath.Join(s.remote, "a.txt")); got != "server edit" {
		t.Fatalf("server file changed to %q", got)
	}
	if !strings.Contains(fileText(filepath.Join(s.proj, ".sftpx", "conflicts")), "a.txt") {
		t.Fatal("conflicts file lacks a.txt")
	}
	if code := w.stop(t); code != 0 {
		t.Fatalf("exit %d", code)
	}
}

type watchStateDoc struct {
	Idle      bool `json:"idle"`
	Batches   int  `json:"batches"`
	Pending   int  `json:"pending"`
	ServerPID int  `json:"serverPid"`
}

// readWatchState is lock/state.json; a missing or partial file reads as the zero value.
func readWatchState(s sandbox) watchStateDoc {
	var st watchStateDoc
	data, err := os.ReadFile(filepath.Join(s.proj, ".sftpx", "lock", "state.json"))
	if err == nil {
		json.Unmarshal(data, &st)
	}
	return st
}

// TestWatchEventsGoesIdleAfterOneBatch: the watch writes its own log and state files inside .sftpx; those writes
// must not wake batches, or an idle watch would never be idle.
func TestWatchEventsGoesIdleAfterOneBatch(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	w := startWatch(t, s, map[string]any{"mode": "events"})
	w.waitFor(t, "watch sends only new changes")
	writeAt(t, filepath.Join(s.proj, "idle.txt"), "once")
	eventually(t, 30*time.Second, "the file on the server", func() bool {
		return fileText(filepath.Join(s.remote, "idle.txt")) == "once"
	}, w.text)
	eventually(t, 30*time.Second, "the watch is idle", func() bool {
		st := readWatchState(s)
		return st.Idle && st.Pending == 0 && st.Batches == 1
	}, w.text)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if st := readWatchState(s); st.Batches != 1 || !st.Idle {
			t.Fatalf("the idle watch woke up again: batches %d, idle %v, pending %d", st.Batches, st.Idle, st.Pending)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if code := w.stop(t); code != 0 {
		t.Fatalf("exit %d", code)
	}
}
