package tests

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestTrayHelpExitsZero: --help works on every OS and names the usage.
func TestTrayHelpExitsZero(t *testing.T) {
	s := newSandbox(t)
	r := s.run(t, s.proj, "tray", "--help")
	expectCode(t, r, 0)
	if !strings.Contains(r.out, "usage: sftpx tray") {
		t.Fatalf("usage missing:\n%s", r.out)
	}
}

// TestTrayListedInHelp: the command appears in sftpx --help with its summary.
func TestTrayListedInHelp(t *testing.T) {
	s := newSandbox(t)
	r := s.run(t, s.proj, "--help")
	expectCode(t, r, 0)
	if !strings.Contains(r.out, "\n  tray ") {
		t.Fatalf("tray not listed:\n%s", r.out)
	}
}

// TestTrayOutsideWindowsExitsTwo: off Windows every form says so, exits 2 and writes nothing.
func TestTrayOutsideWindowsExitsTwo(t *testing.T) {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		t.Skip("the tray runs on Windows and macOS")
	}
	s := newSandbox(t)
	for _, args := range [][]string{{"tray"}, {"tray", "--install"}, {"tray", "--uninstall"}, {"tray", "--no-restart"}} {
		r := s.run(t, s.proj, args...)
		expectCode(t, r, 2)
		if !strings.Contains(r.err, "Windows and macOS") || !strings.Contains(r.err, `"sftpx ui"`) || !strings.Contains(r.err, `"sftpx ps"`) {
			t.Fatalf("%v: message %q", args, r.err)
		}
	}
	if _, err := os.Stat(filepath.Join(s.home, ".sftpx")); !os.IsNotExist(err) {
		t.Fatal("the tray wrote files outside Windows")
	}
}
