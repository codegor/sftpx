package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"sftpx/internal/state"
	"sftpx/internal/watch"
)

func TestWatchBannerWording(t *testing.T) {
	const tail = "watch sends only new changes. Ctrl+C stops it. Log: .sftpx/log"
	cases := []struct {
		name          string
		missing       bool
		same, old     int
		wantSecondLn  string
		wantLineCount int
	}{
		{"none differ", false, 214, 0, "all 214 files are the same on the server", 3},
		{"one difference", false, 3, 1, "1 old difference is not sent; see: sftpx diff", 3},
		{"many differences", false, 3, 12, "12 old differences are not sent; see: sftpx diff", 3},
		{"remote folder missing", true, 0, 5, `the remote folder does not exist yet; it is created with the first change. Run "sftpx up" first to send the existing files`, 3},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			lines := watchBanner("myproject", "srv:/var/www/myproject", "events", 8412, c.missing, c.same, c.old)
			if len(lines) != c.wantLineCount {
				t.Fatalf("lines = %q", lines)
			}
			if lines[0] != "watching: myproject -> srv:/var/www/myproject   mode events   pid 8412" {
				t.Errorf("first line = %q", lines[0])
			}
			if lines[1] != c.wantSecondLn {
				t.Errorf("second line = %q, want %q", lines[1], c.wantSecondLn)
			}
			if lines[2] != tail {
				t.Errorf("third line = %q", lines[2])
			}
		})
	}
}

func TestChooseAskerFollowsTheTestHook(t *testing.T) {
	ask := func() (watch.Answer, error) {
		return chooseAsker().ConfirmDeletes(t.Context(), "p", "h:/r", []string{"a"})
	}
	t.Setenv("SFTPX_TEST_DELETE_ANSWER", "yes")
	if ans, err := ask(); ans != watch.Yes || err != nil {
		t.Errorf("yes: %v, %v", ans, err)
	}
	t.Setenv("SFTPX_TEST_DELETE_ANSWER", "no")
	if ans, err := ask(); ans != watch.No || err != nil {
		t.Errorf("no: %v, %v", ans, err)
	}
	t.Setenv("SFTPX_TEST_DELETE_ANSWER", "nodesktop")
	if _, err := ask(); err != watch.ErrNoDesktop {
		t.Errorf("nodesktop: %v", err)
	}
	t.Setenv("SFTPX_TEST_DELETE_ANSWER", "wait")
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	began := time.Now()
	if _, err := chooseAsker().ConfirmDeletes(ctx, "p", "h:/r", []string{"a"}); err == nil || time.Since(began) < 100*time.Millisecond {
		t.Errorf("wait: answered after %v with %v; it must stay open until the watch ends", time.Since(began), err)
	}
	cancel()
	t.Setenv("SFTPX_TEST_DELETE_ANSWER", "")
	if runtime.GOOS != "windows" {
		if _, err := ask(); err != watch.ErrNoDesktop {
			t.Errorf("no hook on %s: %v, want no desktop", runtime.GOOS, err)
		}
	}
}

func TestWatchUsageErrors(t *testing.T) {
	run := func(args ...string) (int, string, string) {
		var out, errb bytes.Buffer
		code := Run(args, nil, &out, &errb)
		return code, out.String(), errb.String()
	}
	if code, out, _ := run("watch", "--help"); code != 0 || !strings.Contains(out, "usage: sftpx watch") || !strings.Contains(out, "example: sftpx watch") {
		t.Errorf("watch --help: exit %d, out %q", code, out)
	}
	if code, _, errs := run("watch", "--json"); code != 2 || !strings.Contains(errs, "unknown option --json, this command has no options") {
		t.Errorf("watch --json: exit %d, err %q", code, errs)
	}
	if code, _, errs := run("watch", "x"); code != 2 || !strings.Contains(errs, "watch takes no path (see: sftpx watch --help)") {
		t.Errorf("watch x: exit %d, err %q", code, errs)
	}
}

// watchRoot is a project folder with a lock that belongs to this very process (so it counts as running).
func watchRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	lock, err := state.Acquire(root, os.Getpid(), state.PidAlive)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lock.Release() })
	return root
}

func writeState(t *testing.T, root string, ws state.WatchState, written time.Time) {
	t.Helper()
	if err := state.WriteWatchState(root, ws, written); err != nil {
		t.Fatal(err)
	}
}

var statusNow = time.Date(2026, 12, 2, 14, 3, 23, 0, time.FixedZone("", 2*3600))

func runningState() state.WatchState {
	return state.WatchState{
		PID: os.Getpid(), Started: "2026-12-02T14:02:11+02:00", Mode: "events", Connection: "connected",
		LastSync: "2026-12-02T14:03:11+02:00", LastSyncFiles: 3, Idle: true,
		Problems: []state.WatchProblem{{Path: "config/app.php", Kind: "permission", Text: "! PERMISSION config/app.php"}},
	}
}

func TestWatchStatusRunning(t *testing.T) {
	root := watchRoot(t)
	writeState(t, root, runningState(), statusNow.Add(-2*time.Second))
	v := watchStatus(root, statusNow)
	if v.State != "running" {
		t.Fatalf("state = %q", v.State)
	}
	if want := "(pid " + strconv.Itoa(os.Getpid()) + ", since 14:02, mode events, connected)"; v.Note != want {
		t.Fatalf("note = %q, want %q", v.Note, want)
	}
	wantLines := []string{"sync       12 s ago: 3 file(s)", "pending    none", "problems   1: config/app.php (permission)"}
	if strings.Join(v.Lines, "\n") != strings.Join(wantLines, "\n") {
		t.Fatalf("lines = %q", v.Lines)
	}
	if v.Info == nil || v.Info.Mode != "events" || v.Info.SilentSeconds != 0 || v.Info.PID != os.Getpid() {
		t.Fatalf("info = %+v", v.Info)
	}
}

func TestWatchStatusPendingHeldAndReconnecting(t *testing.T) {
	root := watchRoot(t)
	ws := runningState()
	ws.Problems = nil
	ws.LastSync = ""
	ws.Pending = 3
	ws.HeldDeletes = 2
	ws.Connection = "reconnecting"
	ws.ConnectionNote = "ssh exited 255"
	writeState(t, root, ws, statusNow)
	v := watchStatus(root, statusNow)
	want := []string{"sync       never", "pending    3 change(s), 2 delete(s) wait for an answer, connection lost: ssh exited 255", "problems   none"}
	if strings.Join(v.Lines, "\n") != strings.Join(want, "\n") {
		t.Fatalf("lines = %q", v.Lines)
	}
}

func TestWatchStatusSilentWatch(t *testing.T) {
	root := watchRoot(t)
	writeState(t, root, runningState(), statusNow.Add(-41*time.Second))
	v := watchStatus(root, statusNow)
	if v.State != "running" || v.Note != "(pid "+strconv.Itoa(os.Getpid())+") but silent for 41 s" {
		t.Fatalf("state %q, note %q", v.State, v.Note)
	}
	if v.Info == nil || v.Info.SilentSeconds != 41 {
		t.Fatalf("info = %+v", v.Info)
	}
}

func TestWatchStatusRunningWithoutStateFileYet(t *testing.T) {
	root := watchRoot(t)
	v := watchStatus(root, statusNow)
	if v.State != "running" || v.Note != "(pid "+strconv.Itoa(os.Getpid())+")" || v.Info != nil || len(v.Lines) != 0 {
		t.Fatalf("view = %+v", v)
	}
}

func TestWatchStatusStoppedAndStale(t *testing.T) {
	empty := t.TempDir()
	if v := watchStatus(empty, statusNow); v.State != "stopped" || v.Note != "(start it with: sftpx start)" || v.Info != nil {
		t.Fatalf("no lock: %+v", v)
	}
	root := t.TempDir()
	dir := filepath.Join(root, ".sftpx", "lock")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pid"), []byte("2147483000\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	v := watchStatus(root, statusNow)
	if v.State != "stopped" || v.Note != "(the last watch, pid 2147483000, ended without cleaning up)" || v.Info != nil {
		t.Fatalf("stale lock: %+v", v)
	}
}

func TestStatusTextAndJSONForTheWatchStates(t *testing.T) {
	root := watchRoot(t)
	writeState(t, root, runningState(), statusNow.Add(-2*time.Second))
	running := watchStatus(root, statusNow)
	stopped := watchStatus(t.TempDir(), statusNow)

	var text bytes.Buffer
	printStatus(&text, statusReport{WatchState: running.State, WatchNote: running.Note, watchLines: running.Lines, Conflicts: []string{"2026-12-02T14:03:11+02:00 a.txt"}})
	for _, want := range []string{
		"state      running (pid " + strconv.Itoa(os.Getpid()) + ", since 14:02, mode events, connected)",
		"sync       12 s ago: 3 file(s)", "pending    none", "problems   1: config/app.php (permission)",
		"conflicts  1 open", "  2026-12-02T14:03:11+02:00 a.txt",
	} {
		if !strings.Contains(text.String(), want) {
			t.Errorf("status text lacks %q:\n%s", want, text.String())
		}
	}
	text.Reset()
	printStatus(&text, statusReport{WatchState: stopped.State, WatchNote: stopped.Note})
	if !strings.Contains(text.String(), "state      stopped (start it with: sftpx start)") {
		t.Errorf("stopped text:\n%s", text.String())
	}

	var doc map[string]any
	data, err := json.Marshal(statusReport{WatchState: running.State, WatchNote: running.Note, WatchInfo: running.Info})
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	info, _ := doc["watchInfo"].(map[string]any)
	if doc["watchState"] != "running" || info == nil || info["mode"] != "events" || info["silentSeconds"] != float64(0) {
		t.Fatalf("running json = %s", data)
	}
	if _, has := info["seq"]; has {
		t.Error("watchInfo carries seq")
	}
	if _, has := info["updated"]; has {
		t.Error("watchInfo carries updated")
	}
	data, _ = json.Marshal(statusReport{WatchState: stopped.State, WatchNote: stopped.Note, WatchInfo: stopped.Info})
	if !strings.Contains(string(data), `"watchState":"stopped"`) || !strings.Contains(string(data), `"watchInfo":null`) {
		t.Fatalf("stopped json = %s", data)
	}
}

func TestLogSinkTimePrefixesColourAndWriteError(t *testing.T) {
	root := newLogRoot(t)
	var out, errw bytes.Buffer
	s := openLogSink(root, &out, &errw, true)
	s.now = func() time.Time { return time.Date(2026, 12, 2, 14, 3, 11, 0, time.Local) }
	s.Info("sent a.txt")
	s.Problem("! CONFLICT a.txt")
	s.Problem("plain problem text")
	s.Close()
	if out.String() != "14:03:11  sent a.txt\n" {
		t.Errorf("stdout = %q", out.String())
	}
	if want := "\x1b[31m14:03:11  ! CONFLICT a.txt\x1b[0m\n14:03:11  plain problem text\n"; errw.String() != want {
		t.Errorf("stderr = %q, want %q", errw.String(), want)
	}
	if !strings.HasPrefix(readWatchLog(t, root), "2026-12-02 14:03:11  sent a.txt\n") {
		t.Errorf("log = %q", readWatchLog(t, root))
	}

	var out2, err2 bytes.Buffer
	broken := openLogSink(root, &out2, &err2, false)
	broken.file.Close()
	broken.Info("one")
	broken.Info("two")
	if n := strings.Count(err2.String(), "note: cannot write .sftpx/log"); n != 1 {
		t.Errorf("write error reported %d times, want once:\n%s", n, err2.String())
	}
	if !strings.Contains(out2.String(), "one") || !strings.Contains(out2.String(), "two") {
		t.Errorf("a log write error stopped the terminal lines: %q", out2.String())
	}
}

func TestEventsLine(t *testing.T) {
	ws := state.WatchState{Mode: "events", LastProbe: statusNow.Add(-4 * time.Minute).Format(time.RFC3339)}
	if got := eventsLine(ws, statusNow, 10); got != "events     ok (probe 4 min ago)" {
		t.Fatalf("ok: %q", got)
	}
	since := time.Date(2026, 12, 2, 14, 5, 0, 0, time.Local)
	ws = state.WatchState{Mode: "poll", ModeReason: "probe: no create event in 5 s", ModeSince: since.Format(time.RFC3339)}
	if got := eventsLine(ws, statusNow, 10); got != "events     FAILED since 14:05 (probe: no create event in 5 s): using poll; next check within 10 min" {
		t.Fatalf("failed: %q", got)
	}
	if got := eventsLine(state.WatchState{Mode: "poll"}, statusNow, 10); got != "events     off (watch.mode is poll)" {
		t.Fatalf("off: %q", got)
	}
}

func TestWatchStatusJSONHasProbeAndBaseline(t *testing.T) {
	root := watchRoot(t)
	ws := runningState()
	ws.LastProbe, ws.ProbeNote, ws.BaseSame, ws.BaseOld, ws.RemoteMissing = statusNow.Format(time.RFC3339), "n", 7, 2, true
	writeState(t, root, ws, statusNow)
	v := watchStatus(root, statusNow)
	if v.Info == nil || v.Info.LastProbe == "" || v.Info.ProbeNote != "n" || v.Info.BaseSame != 7 || v.Info.BaseOld != 2 || !v.Info.RemoteMissing {
		t.Fatalf("info = %+v", v.Info)
	}
}
