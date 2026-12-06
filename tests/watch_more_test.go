package tests

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestWatchEchoGuardDownIsNotSentBack: down writes a server file onto the local folder; the watch must see it
// as already on the server (same size, whole-second mtime) and send nothing back.
func TestWatchEchoGuardDownIsNotSentBack(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	writeAt(t, filepath.Join(s.proj, "a.txt"), "one")
	expectCode(t, s.run(t, s.proj, "up", "-y"), 0)
	w := startWatch(t, s, nil)
	w.waitFor(t, "watch sends only new changes")
	remote := filepath.Join(s.remote, "a.txt")
	writeAt(t, remote, "server two!")
	when := time.Now().Add(time.Hour).Truncate(time.Second)
	if err := os.Chtimes(remote, when, when); err != nil {
		t.Fatal(err)
	}
	expectCode(t, s.run(t, s.proj, "down", "-y"), 0)
	w.waitFor(t, "already on the server: 1 file(s), not sent again")
	if got := fileText(remote); got != "server two!" {
		t.Fatalf("server file is %q", got)
	}
	if info, err := os.Stat(remote); err != nil || info.ModTime().Unix() != when.Unix() {
		t.Fatalf("server mtime changed: %v %v", info, err)
	}
	if strings.Contains(w.text(), "sent a.txt") {
		t.Fatalf("the echo was sent back:\n%s", w.text())
	}
	if code := w.stop(t); code != 0 {
		t.Fatalf("exit %d", code)
	}
}

func watchIgnoredFilesNeverReachTheServer(t *testing.T, mode string) {
	s := newSandbox(t)
	s.initProject(t)
	w := startWatch(t, s, map[string]any{"mode": mode})
	w.waitFor(t, "watch sends only new changes")
	writeAt(t, filepath.Join(s.proj, "x.log"), "log")
	writeAt(t, filepath.Join(s.proj, "node_modules", "x.js"), "x")
	writeAt(t, filepath.Join(s.proj, ".git", "x"), "g")
	writeAt(t, filepath.Join(s.proj, ".x.txt.sftpx-part"), "p")
	writeAt(t, filepath.Join(s.proj, "visible.txt"), "yes")
	eventually(t, 30*time.Second, "the visible file on the server", func() bool {
		return fileText(filepath.Join(s.remote, "visible.txt")) == "yes"
	}, w.text)
	for _, p := range []string{"x.log", "node_modules", ".git", ".x.txt.sftpx-part", ".sftpx"} {
		if exists(filepath.Join(s.remote, p)) {
			t.Errorf("%s reached the server", p)
		}
	}
	if code := w.stop(t); code != 0 {
		t.Fatalf("exit %d", code)
	}
}

func TestWatchIgnoredFilesNeverReachTheServer(t *testing.T) {
	watchIgnoredFilesNeverReachTheServer(t, "poll")
}

func TestWatchEventsIgnoredFilesNeverReachTheServer(t *testing.T) {
	watchIgnoredFilesNeverReachTheServer(t, "events")
}

// TestWatchFolderRenameUploadsThenDeletes: five files under a renamed folder arrive under the new name, the old
// names are deleted (5 is below deleteMax), and the emptied old folder is removed.
func watchFolderRenameUploadsThenDeletes(t *testing.T, mode string) {
	s := newSandbox(t)
	s.initProject(t)
	w := startWatch(t, s, map[string]any{"mode": mode})
	w.waitFor(t, "watch sends only new changes")
	for i := 1; i <= 5; i++ {
		writeAt(t, filepath.Join(s.proj, "old", "f"+string(rune('0'+i))+".txt"), "data")
	}
	eventually(t, 30*time.Second, "the old folder on the server", func() bool {
		return exists(filepath.Join(s.remote, "old", "f5.txt"))
	}, w.text)
	if err := os.Rename(filepath.Join(s.proj, "old"), filepath.Join(s.proj, "new")); err != nil {
		t.Fatal(err)
	}
	eventually(t, 30*time.Second, "the renamed folder on the server", func() bool {
		return exists(filepath.Join(s.remote, "new", "f5.txt")) && !exists(filepath.Join(s.remote, "old"))
	}, w.text)
	if code := w.stop(t); code != 0 {
		t.Fatalf("exit %d", code)
	}
}

func TestWatchFolderRenameUploadsThenDeletes(t *testing.T) {
	watchFolderRenameUploadsThenDeletes(t, "poll")
}

func TestWatchEventsFolderRenameUploadsThenDeletes(t *testing.T) {
	watchFolderRenameUploadsThenDeletes(t, "events")
}

// TestWatchOddFileNamesArrive: names with spaces, quotes, dollar signs, brackets, backticks and non-ASCII
// arrive intact; nothing a name spells out is run.
func watchOddFileNamesArrive(t *testing.T, mode string) {
	s := newSandbox(t)
	s.initProject(t)
	names := []string{"a b.txt", "it's.txt", "$x.txt", "a[1].txt", "a`touch pwned2`.txt", "$(touch pwned).txt", "ü-日本.txt", "-dash.txt"}
	if runtime.GOOS != "windows" {
		names = append(names, `say "hi".txt`)
	}
	w := startWatch(t, s, map[string]any{"mode": mode})
	w.waitFor(t, "watch sends only new changes")
	for _, n := range names {
		writeAt(t, filepath.Join(s.proj, n), "content of "+n)
	}
	eventually(t, 30*time.Second, "all odd names on the server", func() bool {
		for _, n := range names {
			if fileText(filepath.Join(s.remote, n)) != "content of "+n {
				return false
			}
		}
		return true
	}, w.text)
	if code := w.stop(t); code != 0 {
		t.Fatalf("exit %d", code)
	}
	for _, dir := range []string{s.proj, s.remote, s.home} {
		if m, _ := filepath.Glob(filepath.Join(dir, "pwned*")); len(m) > 0 {
			t.Errorf("command injection left %v in %s", m, dir)
		}
	}
}

func TestWatchOddFileNamesArrive(t *testing.T) {
	watchOddFileNamesArrive(t, "poll")
}

func TestWatchEventsOddFileNamesArrive(t *testing.T) {
	watchOddFileNamesArrive(t, "events")
}

// TestWatchPlainOutput: a watch with pipes has no colour codes and no carriage returns, and every line after
// the banner starts with a time stamp.
func TestWatchPlainOutput(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	w := startWatch(t, s, nil)
	w.waitFor(t, "watch sends only new changes")
	writeAt(t, filepath.Join(s.proj, "plain.txt"), "plain")
	eventually(t, 30*time.Second, "the file on the server", func() bool {
		return fileText(filepath.Join(s.remote, "plain.txt")) == "plain"
	}, w.text)
	if code := w.stop(t); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if strings.ContainsAny(w.text(), "\r\x1b") {
		t.Fatalf("control characters in the output: %q", w.text())
	}
	stamp := regexp.MustCompile(`^\d{2}:\d{2}:\d{2}  `)
	after := false
	for _, line := range strings.Split(strings.TrimSpace(w.out.String()), "\n") {
		if after && !stamp.MatchString(line) {
			t.Errorf("line without a time stamp: %q", line)
		}
		if strings.HasPrefix(line, "watch sends only new changes") {
			after = true
		}
	}
}

func TestWatchStatusWhileRunning(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	w := startWatch(t, s, nil)
	w.waitFor(t, "watch sends only new changes")
	r := s.run(t, s.proj, "status")
	if !strings.Contains(r.out, "running (pid ") {
		t.Fatalf("status while running:\n%s", r.out)
	}
	j := s.run(t, s.proj, "status", "--json")
	expectCode(t, j, 0)
	var doc struct {
		WatchState string `json:"watchState"`
		WatchInfo  *struct {
			PID  int    `json:"pid"`
			Mode string `json:"mode"`
		} `json:"watchInfo"`
	}
	if err := json.Unmarshal([]byte(j.out), &doc); err != nil {
		t.Fatalf("status --json: %v\n%s", err, j.out)
	}
	if doc.WatchState != "running" || doc.WatchInfo == nil || doc.WatchInfo.PID != w.cmd.Process.Pid || doc.WatchInfo.Mode != "poll" {
		t.Fatalf("status --json while running:\n%s", j.out)
	}
	if code := w.stop(t); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if after := s.run(t, s.proj, "status"); !strings.Contains(after.out, "stopped") {
		t.Fatalf("status after the stop:\n%s", after.out)
	}
}

// TestWatchRefusedSecondWatchKeepsTheLog: a refused watch must not rotate the log the running watch writes to.
func TestWatchRefusedSecondWatchKeepsTheLog(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	w := startWatch(t, s, nil)
	w.waitFor(t, "watch sends only new changes")
	logPath := filepath.Join(s.proj, ".sftpx", "log")
	f, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(strings.Repeat("x\n", 600000)); err != nil {
		t.Fatal(err)
	}
	f.Close()
	expectCode(t, s.run(t, s.proj, "watch"), 1)
	if exists(logPath + ".1") {
		t.Fatal("the refused watch rotated the log of the running one")
	}
	if fi, err := os.Stat(logPath); err != nil || fi.Size() < 1<<20 {
		t.Fatalf("log = %v, %v", fi, err)
	}
	if code := w.stop(t); code != 0 {
		t.Fatalf("exit %d", code)
	}
}
