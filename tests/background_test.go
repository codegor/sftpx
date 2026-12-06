package tests

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// runEnv runs the binary in dir with the sandbox environment, the fake remote and extra variables.
func runEnv(t *testing.T, s sandbox, dir string, env []string, args ...string) result {
	t.Helper()
	cmd := exec.Command(binPath, args...)
	cmd.Dir = dir
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "SFTPX_FAKE_REMOTE=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "HOME="+s.home, "USERPROFILE="+s.home, "SFTPX_FAKE_REMOTE=1")
	cmd.Env = append(cmd.Env, env...)
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	code := 0
	if err := cmd.Run(); err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatal(err)
		}
		code = ee.ExitCode()
	}
	return result{out: out.String(), err: errb.String(), code: code}
}

var pidInText = regexp.MustCompile(`pid (\d+)`)

func pidOf(t *testing.T, text string) int {
	t.Helper()
	m := pidInText.FindStringSubmatch(text)
	if m == nil {
		t.Fatalf("no pid in %q", text)
	}
	pid, _ := strconv.Atoi(m[1])
	return pid
}

// bgProject is a sandbox with the e2e watch config (poll, short timings) and a cleanup that leaves no watch behind.
func bgProject(t *testing.T, cfg map[string]any) sandbox {
	t.Helper()
	s := newSandbox(t)
	s.initProject(t)
	base := map[string]any{"mode": "poll", "quietMs": 300, "maxWaitMs": 2000, "pollMs": 100}
	for k, v := range cfg {
		base[k] = v
	}
	setWatchConfig(t, s, base)
	stopWatchOnCleanup(t, s)
	return s
}

// stopWatchOnCleanup stops the project's watch when the test ends, and kills its pid if stop did not end it.
func stopWatchOnCleanup(t *testing.T, s sandbox) {
	t.Helper()
	t.Cleanup(func() {
		pid, _ := strconv.Atoi(strings.TrimSpace(fileText(filepath.Join(s.proj, ".sftpx", "lock", "pid"))))
		runEnv(t, s, s.proj, []string{"SFTPX_TEST_STOP_GRACE_MS=500"}, "stop")
		if pid > 0 && processAlive(pid) {
			if p, err := os.FindProcess(pid); err == nil {
				p.Kill()
			}
		}
	})
}

func lockGone(s sandbox) bool {
	return !exists(filepath.Join(s.proj, ".sftpx", "lock"))
}

func TestStartStopBasic(t *testing.T) {
	s := bgProject(t, nil)
	r := runEnv(t, s, s.proj, nil, "start")
	if r.code != 0 || !strings.Contains(r.out, "started: ") || !strings.Contains(r.out, "mode poll") ||
		!strings.Contains(r.out, "sftpx log shows what it does; sftpx stop ends it.") {
		t.Fatalf("start (%d):\n%s\n%s", r.code, r.out, r.err)
	}
	pid := pidOf(t, r.out)
	if lock := strings.TrimSpace(fileText(filepath.Join(s.proj, ".sftpx", "lock", "pid"))); lock != strconv.Itoa(pid) || !processAlive(pid) {
		t.Fatalf("lock pid %q, printed pid %d, alive %v", lock, pid, processAlive(pid))
	}
	writeAt(t, filepath.Join(s.proj, "new.txt"), "hello")
	eventually(t, 20*time.Second, "the new file reaches the server", func() bool {
		return fileText(filepath.Join(s.remote, "new.txt")) == "hello"
	}, func() string { return fileText(filepath.Join(s.proj, ".sftpx", "log")) })
	st := runEnv(t, s, s.proj, nil, "stop")
	if st.code != 0 || !strings.Contains(st.out, "stopped: ") || strings.Contains(st.out, "killed") {
		t.Fatalf("stop (%d):\n%s\n%s", st.code, st.out, st.err)
	}
	eventually(t, 10*time.Second, "the watch process ends", func() bool { return !processAlive(pid) }, func() string { return "" })
	if !lockGone(s) {
		t.Fatal("the lock folder is left after stop")
	}
}

func TestStartLosesRace(t *testing.T) {
	s := bgProject(t, nil)
	var wg sync.WaitGroup
	results := make([]result, 2)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i] = runEnv(t, s, s.proj, nil, "start")
		}(i)
	}
	wg.Wait()
	for i, r := range results {
		if r.code != 0 {
			t.Fatalf("start %d of two at once (%d):\n%s\n%s", i, r.code, r.out, r.err)
		}
	}
	a, b := pidOf(t, results[0].out), pidOf(t, results[1].out)
	if a != b {
		t.Fatalf("two watches for one project: pids %d and %d\n%s\n%s", a, b, results[0].out, results[1].out)
	}
	if !strings.Contains(results[0].out+results[1].out, "already running (pid ") {
		t.Fatalf("no start said already running:\n%s\n%s", results[0].out, results[1].out)
	}
}

func TestStopKillsAfterGraceNoOrphan(t *testing.T) {
	s := bgProject(t, nil)
	r := runEnv(t, s, s.proj, []string{"SFTPX_TEST_IGNORE_STOP=1"}, "start")
	if r.code != 0 {
		t.Fatalf("start (%d): %s", r.code, r.err)
	}
	pid := pidOf(t, r.out)
	writeAt(t, filepath.Join(s.proj, "a.txt"), "a")
	server := 0
	eventually(t, 20*time.Second, "a batch opens the server connection", func() bool {
		server = readWatchState(s).ServerPID
		return fileText(filepath.Join(s.remote, "a.txt")) == "a" && server != 0
	}, func() string { return fileText(filepath.Join(s.proj, ".sftpx", "log")) })
	st := runEnv(t, s, s.proj, []string{"SFTPX_TEST_STOP_GRACE_MS=500"}, "stop")
	if st.code != 0 || !strings.Contains(st.err, "did not stop in 5 s: killing pid "+strconv.Itoa(pid)) ||
		!strings.Contains(st.out, "killed after 5 s") {
		t.Fatalf("stop (%d):\n%s\n%s", st.code, st.out, st.err)
	}
	if processAlive(pid) {
		t.Fatalf("the watch pid %d still runs after the kill", pid)
	}
	if !lockGone(s) {
		t.Fatal("the lock folder is left after the kill")
	}
	if runtime.GOOS == "windows" {
		return // serverPid is an msys pid there; the job test of internal/proj covers the children
	}
	eventually(t, 20*time.Second, "the server script ends with the killed watch", func() bool { return !processAlive(server) },
		func() string { return "serverPid " + strconv.Itoa(server) + " still runs" })
}

func TestStartStallKillsTree(t *testing.T) {
	s := bgProject(t, nil)
	r := runEnv(t, s, s.proj, []string{"SFTPX_TEST_HANG_PHASE=list", "SFTPX_TEST_START_STALL_MS=1500"}, "start")
	if r.code != 1 || !strings.Contains(r.err, `no progress for 1500 ms in phase "list"`) {
		t.Fatalf("start (%d):\n%s\n%s", r.code, r.out, r.err)
	}
	if !lockGone(s) {
		t.Fatal("the stalled watch left its lock")
	}
	if !exists(filepath.Join(s.proj, ".sftpx", "start.err")) {
		t.Fatal("start.err is missing")
	}
}

func TestStartSlowBaselineProgresses(t *testing.T) {
	s := bgProject(t, nil)
	r := runEnv(t, s, s.proj, []string{"SFTPX_TEST_HANG_PHASE=slow:list", "SFTPX_TEST_START_STALL_MS=1500"}, "start")
	if r.code != 0 || !strings.Contains(r.out, "started: ") || !strings.Contains(r.err, "starting ") {
		t.Fatalf("a start that progresses for longer than the stall limit failed (%d):\n%s\n%s", r.code, r.out, r.err)
	}
}

func TestStopNotRunningAndStaleLock(t *testing.T) {
	s := bgProject(t, nil)
	if r := runEnv(t, s, s.proj, nil, "stop"); r.code != 0 || strings.TrimSpace(r.out) != "not running" {
		t.Fatalf("stop without a lock (%d): %q %q", r.code, r.out, r.err)
	}
	done := exec.Command(binPath, "version")
	if err := done.Run(); err != nil {
		t.Fatal(err)
	}
	dead := done.Process.Pid
	writeAt(t, filepath.Join(s.proj, ".sftpx", "lock", "pid"), strconv.Itoa(dead)+"\n")
	r := runEnv(t, s, s.proj, nil, "stop")
	if r.code != 0 || !strings.Contains(r.out, "not running (removed a stale lock, pid "+strconv.Itoa(dead)+")") || !lockGone(s) {
		t.Fatalf("stale lock (%d): %q %q", r.code, r.out, r.err)
	}
}

func TestLogNegativeCountIsAUsageError(t *testing.T) {
	s := bgProject(t, nil)
	r := runEnv(t, s, s.proj, nil, "log", "-n", "-1", "--no-follow")
	if r.code != 2 || strings.Contains(r.err, "panic") {
		t.Fatalf("log -n -1 (%d): %s", r.code, r.err)
	}
}

func TestWaitHeldDeletes(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	for _, n := range []string{"a", "b", "c"} {
		writeAt(t, filepath.Join(s.proj, n+".txt"), n)
		writeAt(t, filepath.Join(s.remote, n+".txt"), n)
	}
	if r := s.run(t, s.proj, "up", "-y", "-f"); r.code != 0 {
		t.Fatalf("up: %s", r.err)
	}
	w := startWatch(t, s, map[string]any{"deleteMax": 2}, "SFTPX_TEST_DELETE_ANSWER=wait")
	w.waitFor(t, "watch sends only new changes")
	for _, n := range []string{"a", "b", "c"} {
		os.Remove(filepath.Join(s.proj, n+".txt"))
	}
	eventually(t, 20*time.Second, "the delete question is open", func() bool {
		return strings.Contains(fileText(filepath.Join(s.proj, ".sftpx", "log")), "delete question")
	}, func() string { return w.text() })
	r := s.run(t, s.proj, "wait", "--json", "--timeout", "20")
	if r.code != 1 || !strings.Contains(r.out, `"reason": "held_deletes"`) {
		t.Fatalf("wait (%d):\n%s\n%s", r.code, r.out, r.err)
	}
	if !exists(filepath.Join(s.remote, "a.txt")) {
		t.Fatal("a held delete reached the server")
	}
	w.stop(t)
}
