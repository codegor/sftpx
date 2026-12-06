package tray

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func useHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return filepath.Join(home, ".sftpx")
}

func TestPidRoundTrip(t *testing.T) {
	useHome(t)
	if _, ok := ReadPid(""); ok {
		t.Fatal("pid before any write")
	}
	if err := WritePid("", 4242); err != nil {
		t.Fatal(err)
	}
	if pid, ok := ReadPid(""); !ok || pid != 4242 {
		t.Fatalf("pid = %d %v", pid, ok)
	}
	RemovePid("")
	if _, ok := ReadPid(""); ok {
		t.Fatal("pid still there after RemovePid")
	}
}

func TestPidFileHasTestSuffix(t *testing.T) {
	d := useHome(t)
	if err := WritePid("abc", 7); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(d, "tray-abc.pid")); err != nil {
		t.Fatalf("suffixed pid file missing: %v", err)
	}
}

func TestErrLineReplacesControlCharacters(t *testing.T) {
	d := useHome(t)
	if err := WriteErr("line one\nline\ttwo"); err != nil {
		t.Fatal(err)
	}
	text := ReadErr()
	if text != "line one?line?two" {
		t.Fatalf("err = %q", text)
	}
	b, _ := os.ReadFile(filepath.Join(d, "tray.err"))
	if strings.Count(string(b), "\n") != 1 {
		t.Fatalf("tray.err has more than one line: %q", b)
	}
	RemoveErr()
	if ReadErr() != "" {
		t.Fatal("RemoveErr did not remove")
	}
}

func TestLogRotatesOverLimit(t *testing.T) {
	d := useHome(t)
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(d, "tray.log")
	if err := os.WriteFile(path, make([]byte, logRotateBytes-1), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := RotateLog(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("small log was rotated")
	}
	if err := os.WriteFile(path, make([]byte, logRotateBytes+1), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := RotateLog(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + ".1"); err != nil {
		t.Fatal("big log was not moved to tray.log.1")
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("tray.log still there after rotation")
	}
}

func TestLogfAppends(t *testing.T) {
	useHome(t)
	Logf("restart: %d started", 1)
	Logf("second %s", "line")
	path, _ := LogPath()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "restart: 1 started\n") || !strings.Contains(string(b), "second line\n") {
		t.Fatalf("log = %q", b)
	}
}
