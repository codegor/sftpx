//go:build windows

package tests

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestWindowsCtrlBreakStop: CTRL_BREAK_EVENT stops a running watch cleanly, like Ctrl+C in a console.
func TestWindowsCtrlBreakStop(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	w := startWatch(t, s, nil)
	w.waitFor(t, "watch sends only new changes")
	w.stopSignal(t)
	if code := w.waitExit(t); code != 0 {
		t.Fatalf("exit %d; stderr:\n%s", code, w.errb.String())
	}
	if exists(filepath.Join(s.proj, ".sftpx", "lock")) {
		t.Fatal("the lock folder is still there after CTRL_BREAK")
	}
	if !strings.Contains(w.out.String(), "stopped: ") {
		t.Fatalf("no stopped line:\n%s", w.out.String())
	}
}

// TestConnWindowsGitBash: the serve script needs <(...), head -c and base64 -w0 from Git's bash. The start
// listing comes back through base64 (OUT), and two separate batches go through the framing.
func TestConnWindowsGitBash(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	writeAt(t, filepath.Join(s.remote, "base.txt"), "already on the server")
	w := startWatch(t, s, nil)
	w.waitFor(t, "watch sends only new changes")
	writeAt(t, filepath.Join(s.proj, "one.txt"), "first batch")
	w.waitFor(t, "batch 1 done")
	writeAt(t, filepath.Join(s.proj, "two.txt"), "second batch")
	w.waitFor(t, "batch 2 done")
	eventually(t, 30*time.Second, "both files on the server", func() bool {
		return fileText(filepath.Join(s.remote, "one.txt")) == "first batch" && fileText(filepath.Join(s.remote, "two.txt")) == "second batch"
	}, w.text)
	for _, bad := range []string{"bad script frame", "bad request", "base64", "head:"} {
		if strings.Contains(w.text(), bad) {
			t.Errorf("the output mentions %q:\n%s", bad, w.text())
		}
	}
	if code := w.stop(t); code != 0 {
		t.Fatalf("exit %d", code)
	}
}
