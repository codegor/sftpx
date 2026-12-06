package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func readWatchLog(t *testing.T, root string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, ".sftpx", "log"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func newLogRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".sftpx"), 0o755); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestLogSinkWritesOnlyWhatEachStreamGets(t *testing.T) {
	root := newLogRoot(t)
	var out, errw bytes.Buffer
	s := openLogSink(root, &out, &errw, false)
	s.Info("shown line")
	s.Problem("! bad line")
	s.Detail("quiet line")
	s.Close()
	log := readWatchLog(t, root)
	for _, want := range []string{"shown line", "! bad line", "quiet line"} {
		if !strings.Contains(log, want) {
			t.Errorf("log lacks %q", want)
		}
	}
	if !strings.Contains(out.String(), "shown line") || strings.Contains(out.String(), "quiet line") || strings.Contains(out.String(), "! bad line") {
		t.Errorf("stdout = %q", out.String())
	}
	if !strings.Contains(errw.String(), "! bad line") || strings.Contains(errw.String(), "quiet line") {
		t.Errorf("stderr = %q", errw.String())
	}
}

func TestLogSinkReplacesControlCharactersSoOneTextIsOneLine(t *testing.T) {
	root := newLogRoot(t)
	var out, errw bytes.Buffer
	s := openLogSink(root, &out, &errw, false)
	s.Detail("name\nFAKE 2025-01-01 00:00:00  injected\rend")
	s.Close()
	lines := strings.Split(strings.TrimSpace(readWatchLog(t, root)), "\n")
	if len(lines) != 1 {
		t.Fatalf("log has %d lines: %q", len(lines), lines)
	}
	if !strings.Contains(lines[0], "name?FAKE 2025-01-01 00:00:00  injected?end") {
		t.Fatalf("line = %q", lines[0])
	}
}

func TestLogSinkRotatesALargeLogAtStart(t *testing.T) {
	root := newLogRoot(t)
	dir := filepath.Join(root, ".sftpx")
	big := bytes.Repeat([]byte("x\n"), logMaxBytes/2+1)
	if err := os.WriteFile(filepath.Join(dir, "log"), big, 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errw bytes.Buffer
	s := openLogSink(root, &out, &errw, false)
	s.Detail("new")
	s.Close()
	if fi, err := os.Stat(filepath.Join(dir, "log.1")); err != nil || fi.Size() != int64(len(big)) {
		t.Fatalf("log.1 = %v, %v", fi, err)
	}
	if n := strings.Count(readWatchLog(t, root), "\n"); n != 1 {
		t.Fatalf("new log has %d lines, want 1", n)
	}
}

func TestAgoTextWords(t *testing.T) {
	now := time.Date(2026, 12, 2, 14, 0, 0, 0, time.UTC)
	cases := []struct {
		ago  time.Duration
		want string
	}{
		{time.Second, "just now"},
		{12 * time.Second, "12 s ago"},
		{3 * time.Minute, "3 min ago"},
		{2 * time.Hour, "2 h ago"},
		{26 * time.Hour, "yesterday"},
	}
	for _, c := range cases {
		if got := agoText(now, now.Add(-c.ago)); got != c.want {
			t.Errorf("ago %s: %q, want %q", c.ago, got, c.want)
		}
	}
	old := now.AddDate(0, 0, -5)
	if got := agoText(now, old); got != old.Format("2006-01-02") {
		t.Errorf("old time: %q", got)
	}
}
