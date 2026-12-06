package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"sftpx/internal/tray"
)

func TestTrayAgo(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	if got := trayAgo(now, ""); got != "-" {
		t.Fatalf("empty = %q", got)
	}
	if got := trayAgo(now, "not a time"); got != "-" {
		t.Fatalf("garbage = %q", got)
	}
	past := now.Add(-30 * time.Second)
	if got := trayAgo(now, past.Format(time.RFC3339)); got != agoText(now, past.Truncate(time.Second)) {
		t.Fatalf("valid = %q", got)
	}
}

func TestTrayHookReadsEnvironment(t *testing.T) {
	t.Setenv("SFTPX_TRAY_INTERVAL_MS", "200")
	t.Setenv("SFTPX_TRAY_RUNKEY", `Software\sftpx-test\one`)
	t.Setenv("SFTPX_TRAY_ASSUME_YES", "1")
	t.Setenv("SFTPX_TRAY_ID", "abc")
	h := trayHook()
	if h.Interval != 200*time.Millisecond || h.RunKey != `Software\sftpx-test\one` || !h.AssumeYes || h.ID != "abc" {
		t.Fatalf("hooks = %+v", h)
	}
}

func TestTrayIsWindowsOnlyElsewhere(t *testing.T) {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		t.Skip("the tray runs on Windows and macOS")
	}
	for _, args := range [][]string{{}, {"--install"}, {"--uninstall"}, {"--no-restart"}} {
		var out, errb bytes.Buffer
		e := &env{stdin: strings.NewReader(""), stdout: &out, stderr: &errb}
		code, err := e.cmdTray(args)
		if err != nil || code != 2 {
			t.Fatalf("%v: code %d err %v", args, code, err)
		}
		msg := errb.String()
		if !strings.Contains(msg, "Windows and macOS") || !strings.Contains(msg, `"sftpx ui"`) || !strings.Contains(msg, `"sftpx ps"`) {
			t.Fatalf("%v: message %q", args, msg)
		}
	}
}

func TestTrayDocsEntry(t *testing.T) {
	d, ok := lookupDoc("tray")
	if !ok || d.part != 6 || !isBuilt(d) {
		t.Fatalf("tray doc = %+v ok %v", d, ok)
	}
	if near := nearest("trai"); near != "tray" {
		t.Fatalf("nearest(trai) = %q", near)
	}
}

func TestTraySnapshotLogsABadRegistryOnce(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	lastRegistryErr = ""
	if err := os.MkdirAll(filepath.Join(home, ".sftpx"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".sftpx", "projects"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if got := (traySource{}).Snapshot(time.Now()); len(got) != 0 {
			t.Fatalf("snapshot of a corrupt registry has %d projects", len(got))
		}
	}
	logPath, err := tray.LogPath()
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(logPath)
	if n := strings.Count(string(data), "cannot read the project list"); n != 1 {
		t.Fatalf("tray.log has %d registry lines, want 1:\n%s", n, data)
	}
}
