package tests

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestProbeFallbackStop: the events fail at the start probe and watch.fallback is "stop". The watch ends at once,
// and its stop toast must still be written although the process ends right after posting it.
func TestProbeFallbackStop(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	toasts := filepath.Join(t.TempDir(), "toasts.txt")
	w := startWatch(t, s, map[string]any{"mode": "events", "fallback": "stop"},
		"SFTPX_TEST_PROBE=drop:2,timeout:300", "SFTPX_TEST_TOAST_FILE="+toasts)
	select {
	case <-w.done:
	case <-time.After(30 * time.Second):
		t.Fatalf("the watch did not end:\n%s", w.text())
	}
	if w.code != 1 || !strings.Contains(w.text(), `-> stopping (watch.fallback is "stop")`) {
		t.Fatalf("exit %d:\n%s", w.code, w.text())
	}
	if got := fileText(toasts); !strings.Contains(got, "auto-sync stopped: file events failed (probe: no create event in 300 ms)") {
		t.Fatalf("toast file %q", got)
	}
	if !lockGone(s) {
		t.Fatal("the lock is left")
	}
}

// TestProbeFailSwitchesToPoll: both start probes fail with the default fallback: the watch runs in poll mode, says
// why, toasts once, status shows the events line, and a new file is still sent.
func TestProbeFailSwitchesToPoll(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	toasts := filepath.Join(t.TempDir(), "toasts.txt")
	w := startWatch(t, s, map[string]any{"mode": "events"},
		"SFTPX_TEST_PROBE=drop:2,timeout:300", "SFTPX_TEST_TOAST_FILE="+toasts)
	w.waitFor(t, "watch sends only new changes")
	const reason = "probe: no create event in 300 ms"
	if !strings.Contains(w.text(), "! EVENTS FAILED ("+reason+") -> poll mode") || !strings.Contains(w.out.String(), "mode poll (fallback: "+reason+")") {
		t.Fatalf("output:\n%s", w.text())
	}
	r := s.run(t, s.proj, "status")
	if !strings.Contains(r.out, "events     FAILED since ") || !strings.Contains(r.out, reason) {
		t.Fatalf("status:\n%s", r.out)
	}
	writeAt(t, filepath.Join(s.proj, "after.txt"), "x")
	eventually(t, 20*time.Second, "poll mode still sends", func() bool {
		return fileText(filepath.Join(s.remote, "after.txt")) == "x"
	}, func() string { return w.text() })
	eventually(t, 10*time.Second, "one toast for the switch", func() bool {
		return strings.Count(fileText(toasts), "now polling") == 1
	}, func() string { return fileText(toasts) })
	w.stop(t)
}

func TestProbePollModeStatusLine(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	w := startWatch(t, s, nil)
	w.waitFor(t, "watch sends only new changes")
	r := s.run(t, s.proj, "status")
	if !strings.Contains(r.out, "events     off (watch.mode is poll)") {
		t.Fatalf("status:\n%s", r.out)
	}
	w.stop(t)
}
