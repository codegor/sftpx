package tests

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

type waitJSON struct {
	OK        bool     `json:"ok"`
	Reason    string   `json:"reason"`
	Watch     string   `json:"watch"`
	OneShot   bool     `json:"oneShot"`
	SentFiles int      `json:"sentFiles"`
	Conflicts []string `json:"conflicts"`
}

// decodeWaitJSON decodes stdout, which must be exactly one JSON document.
func decodeWaitJSON(t *testing.T, out string) waitJSON {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(out))
	var doc waitJSON
	if err := dec.Decode(&doc); err != nil {
		t.Fatalf("wait --json: %v\n%s", err, out)
	}
	if _, err := dec.Token(); err != io.EOF {
		t.Fatalf("stdout holds more than one JSON document:\n%s", out)
	}
	return doc
}

// TestWaitReturnsZeroAfterPendingChangeArrives: the watch has a long quiet time, so the edit is still pending when
// wait runs; wait returns 0 and the file is on the server at that moment.
func TestWaitReturnsZeroAfterPendingChangeArrives(t *testing.T) {
	s := bgProject(t, map[string]any{"quietMs": 3000, "maxWaitMs": 4000})
	expectCode(t, runEnv(t, s, s.proj, nil, "start"), 0)
	writeAt(t, filepath.Join(s.proj, "pending.txt"), "wait for me")
	began := time.Now()
	r := runEnv(t, s, s.proj, nil, "wait")
	took := time.Since(began)
	expectCode(t, r, 0)
	if took >= 2500*time.Millisecond {
		t.Fatalf("wait took %v: the flush did not force the batch past the 3 s quiet time", took)
	}
	if strings.TrimSpace(r.out) != "synced: 1 file(s) sent, nothing pending" {
		t.Fatalf("wait stdout %q", r.out)
	}
	if got := fileText(filepath.Join(s.remote, "pending.txt")); got != "wait for me" {
		t.Fatalf("wait returned 0 but the server has %q", got)
	}
}

// TestWaitReturnsOneOnConflict: the server file changed since the last sync and the local file too. wait exits 1,
// names the file, and --json gives reason "conflict"; the server file is not overwritten.
func TestWaitReturnsOneOnConflict(t *testing.T) {
	s := bgProject(t, nil)
	writeAt(t, filepath.Join(s.proj, "a.txt"), "one")
	expectCode(t, runEnv(t, s, s.proj, nil, "up", "-y"), 0)
	expectCode(t, runEnv(t, s, s.proj, nil, "start"), 0)
	writeAt(t, filepath.Join(s.remote, "a.txt"), "server edit")
	writeAt(t, filepath.Join(s.proj, "a.txt"), "local two, longer")
	eventually(t, 20*time.Second, "the watch records the conflict", func() bool {
		return strings.Contains(fileText(filepath.Join(s.proj, ".sftpx", "conflicts")), "a.txt")
	}, func() string { return fileText(filepath.Join(s.proj, ".sftpx", "log")) })

	r := runEnv(t, s, s.proj, nil, "wait")
	if r.code != 1 || !strings.Contains(r.err, "cannot sync: 1 file(s) in conflict") || !strings.Contains(r.err, "a.txt") {
		t.Fatalf("wait (%d):\nstdout: %s\nstderr: %s", r.code, r.out, r.err)
	}
	if got := fileText(filepath.Join(s.remote, "a.txt")); got != "server edit" {
		t.Fatalf("the conflicting server file changed to %q", got)
	}

	j := runEnv(t, s, s.proj, nil, "wait", "--json")
	expectCode(t, j, 1)
	doc := decodeWaitJSON(t, j.out)
	if doc.OK || doc.Reason != "conflict" || len(doc.Conflicts) != 1 || doc.Conflicts[0] != "a.txt" {
		t.Fatalf("wait --json = %+v", doc)
	}

	expectCode(t, runEnv(t, s, s.proj, nil, "up", "-f", "-y", "a.txt"), 0)
	eventually(t, 20*time.Second, "the server takes the kept local file", func() bool {
		return fileText(filepath.Join(s.remote, "a.txt")) == "local two, longer"
	}, func() string { return fileText(filepath.Join(s.proj, ".sftpx", "log")) })
	expectCode(t, runEnv(t, s, s.proj, nil, "wait", "--timeout", "30"), 0)
}

// noWatchProject is a project folder with no watch running and one local file that wait must send.
func noWatchProject(t *testing.T, name string) sandbox {
	t.Helper()
	s := newSandbox(t)
	s.initProject(t)
	writeAt(t, filepath.Join(s.proj, name), "sent by wait")
	return s
}

// TestWaitWithoutWatchSendsOnce: no watch runs, so wait uploads the change itself, says so, and exits 0.
func TestWaitWithoutWatchSendsOnce(t *testing.T) {
	s := noWatchProject(t, "once.txt")
	r := s.run(t, s.proj, "wait")
	expectCode(t, r, 0)
	if !strings.Contains(r.err, "no watch is running") {
		t.Fatalf("stderr lacks the one-shot note:\n%s", r.err)
	}
	if !strings.HasPrefix(r.out, "synced: no watch is running;") || !strings.Contains(r.out, "sent once") {
		t.Fatalf("stdout %q", r.out)
	}
	if got := fileText(filepath.Join(s.remote, "once.txt")); got != "sent by wait" {
		t.Fatalf("server file %q", got)
	}
}

// TestWaitWithoutWatchJSONIsOneDocument: the --json form of the one-shot upload is one document with oneShot set.
func TestWaitWithoutWatchJSONIsOneDocument(t *testing.T) {
	s := noWatchProject(t, "json.txt")
	r := s.run(t, s.proj, "wait", "--json")
	expectCode(t, r, 0)
	doc := decodeWaitJSON(t, r.out)
	if !doc.OK || doc.Reason != "" || !doc.OneShot || doc.Watch != "not running" || doc.SentFiles != 1 {
		t.Fatalf("wait --json = %+v", doc)
	}
	if got := fileText(filepath.Join(s.remote, "json.txt")); got != "sent by wait" {
		t.Fatalf("server file %q", got)
	}
}

// TestWaitWithoutWatchReportsNewerOnServer: the server file is newer than the local one. The one-shot upload skips
// it, so wait exits 1 with reason newer_on_server and the server file is kept.
func TestWaitWithoutWatchReportsNewerOnServer(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	putFile(t, filepath.Join(s.proj, "n.txt"), "local", 1000000000)
	putFile(t, filepath.Join(s.remote, "n.txt"), "server", 2000000000)
	r := s.run(t, s.proj, "wait", "--json")
	expectCode(t, r, 1)
	doc := decodeWaitJSON(t, r.out)
	if doc.OK || doc.Reason != "newer_on_server" || len(doc.Conflicts) != 1 || doc.Conflicts[0] != "n.txt" {
		t.Fatalf("wait --json = %+v\n%s", doc, r.err)
	}
	if got := fileText(filepath.Join(s.remote, "n.txt")); got != "server" {
		t.Fatalf("the newer server file was overwritten with %q", got)
	}
}

// TestWaitWithoutWatchUploadFailed: the remote path is a file, not a folder, so the one-shot upload fails.
func TestWaitWithoutWatchUploadFailed(t *testing.T) {
	s := noWatchProject(t, "f.txt")
	if err := os.RemoveAll(s.remote); err != nil {
		t.Fatal(err)
	}
	writeAt(t, s.remote, "not a folder")
	r := s.run(t, s.proj, "wait", "--json")
	expectCode(t, r, 1)
	if doc := decodeWaitJSON(t, r.out); doc.OK || doc.Reason != "upload_failed" {
		t.Fatalf("wait --json = %+v\n%s", doc, r.err)
	}
}

// TestWaitWithoutWatchPermission: the server file is read-only, so the one-shot upload reports permission.
func TestWaitWithoutWatchPermission(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs Unix permission bits and a user that is not root")
	}
	s := newSandbox(t)
	s.initProject(t)
	writeAt(t, filepath.Join(s.proj, "ro.txt"), "one")
	expectCode(t, s.run(t, s.proj, "up", "-y"), 0)
	writeAt(t, filepath.Join(s.proj, "ro.txt"), "two!")
	if err := os.Chmod(filepath.Join(s.remote, "ro.txt"), 0o444); err != nil {
		t.Fatal(err)
	}
	r := s.run(t, s.proj, "wait", "--json")
	expectCode(t, r, 1)
	if doc := decodeWaitJSON(t, r.out); doc.Reason != "permission" {
		t.Fatalf("wait --json = %+v\n%s", doc, r.err)
	}
	if got := fileText(filepath.Join(s.remote, "ro.txt")); got != "one" {
		t.Fatalf("the read-only server file changed to %q", got)
	}
}
