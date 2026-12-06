package tests

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func remoteIsDir(s sandbox) bool {
	st, err := os.Stat(s.remote)
	return err == nil && st.IsDir()
}

func missingRemote(t *testing.T, s sandbox) {
	t.Helper()
	s.initProject(t)
	if err := os.RemoveAll(s.remote); err != nil {
		t.Fatal(err)
	}
}

func parseJSONDoc(t *testing.T, out string) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("stdout is not one JSON document: %v\n%s", err, out)
	}
	return doc
}

func TestDownMissingRemoteAnswerYesCreatesIt(t *testing.T) {
	s := newSandbox(t)
	missingRemote(t, s)
	r := runIn(t, s, s.proj, "y\n", true, "down")
	expectCode(t, r, 0)
	if !remoteIsDir(s) || !strings.Contains(r.err, "Create it? [y/N]") || !strings.Contains(r.out, "created srv:") {
		t.Errorf("out %q err %q", r.out, r.err)
	}
	if !strings.Contains(r.out, "nothing to download") {
		t.Errorf("stdout: %s", r.out)
	}
}

func TestDownMissingRemoteAnswerNoCreatesNothing(t *testing.T) {
	s := newSandbox(t)
	missingRemote(t, s)
	r := runIn(t, s, s.proj, "n\n", true, "down")
	expectCode(t, r, 1)
	if remoteIsDir(s) || !strings.Contains(r.err, "nothing was created") {
		t.Errorf("exists %v, err %q", remoteIsDir(s), r.err)
	}
}

func TestDownMissingRemoteWithoutTerminalNeedsYes(t *testing.T) {
	s := newSandbox(t)
	missingRemote(t, s)
	r := s.run(t, s.proj, "down")
	expectCode(t, r, 1)
	if remoteIsDir(s) || !strings.Contains(r.err, "or run again with -y to create it") || strings.Contains(r.err, "Create it?") {
		t.Errorf("exists %v, err %q", remoteIsDir(s), r.err)
	}
}

func TestDownMissingRemoteWithYesCreatesWithoutTerminal(t *testing.T) {
	s := newSandbox(t)
	missingRemote(t, s)
	r := s.run(t, s.proj, "down", "-y")
	expectCode(t, r, 0)
	if !remoteIsDir(s) {
		t.Errorf("remote not created: %s", r.err)
	}
}

func TestDownMissingRemoteJSONWithYes(t *testing.T) {
	s := newSandbox(t)
	missingRemote(t, s)
	r := s.run(t, s.proj, "down", "-y", "--json")
	expectCode(t, r, 0)
	doc := parseJSONDoc(t, r.out)
	if doc["created"] != true || doc["status"] != "nothing" || !strings.Contains(r.err, "created srv:") {
		t.Errorf("doc %v, err %q", doc, r.err)
	}
}

func TestBrowseJSONMissingRemoteWithYes(t *testing.T) {
	s := newSandbox(t)
	missingRemote(t, s)
	r := s.run(t, s.proj, "browse", "--json", "-y")
	expectCode(t, r, 0)
	doc := parseJSONDoc(t, r.out)
	entries, _ := doc["entries"].([]any)
	if doc["created"] != true || len(entries) != 0 || !remoteIsDir(s) {
		t.Errorf("doc %v", doc)
	}
}

func TestBrowseJSONMissingRemoteWithTerminalAnswers(t *testing.T) {
	yes := newSandbox(t)
	missingRemote(t, yes)
	r := runIn(t, yes, yes.proj, "y\n", true, "browse", "--json")
	expectCode(t, r, 0)
	if doc := parseJSONDoc(t, r.out); doc["created"] != true || !remoteIsDir(yes) || !strings.Contains(r.err, "Create it? [y/N]") {
		t.Errorf("yes: doc %v, err %q", doc, r.err)
	}

	no := newSandbox(t)
	missingRemote(t, no)
	r = runIn(t, no, no.proj, "n\n", true, "browse", "--json")
	expectCode(t, r, 1)
	if remoteIsDir(no) || !strings.Contains(r.err, "nothing was created") || r.out != "" {
		t.Errorf("no: exists %v, out %q, err %q", remoteIsDir(no), r.out, r.err)
	}
}

func TestBrowseJSONMissingRemoteWithoutTerminalNeedsYes(t *testing.T) {
	s := newSandbox(t)
	missingRemote(t, s)
	r := s.run(t, s.proj, "browse", "--json")
	expectCode(t, r, 1)
	if remoteIsDir(s) || !strings.Contains(r.err, "or run again with -y to create it") || r.out != "" {
		t.Errorf("exists %v, out %q, err %q", remoteIsDir(s), r.out, r.err)
	}
}

func TestBrowsePickerMissingRemoteAskedBeforeTheScreen(t *testing.T) {
	t.Setenv("SFTPX_TEST_BROWSE_KEYS", "q")
	s := newSandbox(t)
	missingRemote(t, s)
	r := runIn(t, s, s.proj, "y\n", true, "browse")
	expectCode(t, r, 0)
	if !remoteIsDir(s) || !strings.Contains(r.err, "Create it? [y/N]") {
		t.Errorf("exists %v, err %q", remoteIsDir(s), r.err)
	}
}

func TestMissingRemoteMkdirFailureNamesThePath(t *testing.T) {
	s := newSandbox(t)
	blocker := filepath.Join(filepath.Dir(s.remote), "blocker")
	if err := os.WriteFile(blocker, []byte("file"), 0o644); err != nil {
		t.Fatal(err)
	}
	blocked := filepath.Join(blocker, "app")
	if r := s.run(t, s.proj, "init", "--host", "srv", "--remote-path", blocked); r.code != 0 {
		t.Fatalf("init failed (%d): %s", r.code, r.err)
	}
	r := s.run(t, s.proj, "down", "-y")
	expectCode(t, r, 1)
	if !strings.Contains(r.err, "cannot create the remote folder srv:") || !strings.Contains(r.err, `check "remotePath" in`) {
		t.Errorf("err %q", r.err)
	}
}
