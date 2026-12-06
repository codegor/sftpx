package tests

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type browseDoc struct {
	Remote     string `json:"remote"`
	RemoteUser string `json:"remoteUser"`
	Path       string `json:"path"`
	Truncated  bool   `json:"truncated"`
	Entries    []struct {
		Name    string `json:"name"`
		Path    string `json:"path"`
		Type    string `json:"type"`
		Ignored bool   `json:"ignored"`
	} `json:"entries"`
}

// browseSetup writes a config and a small server tree: app/ (app.php, routes/web.php), node_modules/, README.md.
func browseSetup(t *testing.T) sandbox {
	t.Helper()
	s := newSandbox(t)
	if r := s.run(t, s.proj, "init", "--host", "srv", "--remote-path", s.remote); r.code != 0 {
		t.Fatalf("init: %d %s", r.code, r.err)
	}
	putFile(t, filepath.Join(s.remote, "app", "app.php"), "<?php", 1000)
	putFile(t, filepath.Join(s.remote, "app", "routes", "web.php"), "route", 1000)
	putFile(t, filepath.Join(s.remote, "node_modules", "x.js"), "x", 1000)
	putFile(t, filepath.Join(s.remote, "README.md"), "readme", 1000)
	return s
}

func TestBrowseWithoutTerminalExitsTwo(t *testing.T) {
	s := browseSetup(t)
	r := runIn(t, s, s.proj, "", false, "browse")
	if r.code != 2 || r.out != "" {
		t.Fatalf("exit %d, stdout %q, want exit 2 and no stdout", r.code, r.out)
	}
	for _, want := range []string{"browse needs a terminal", "--json", "--plain", "down <path> -y"} {
		if !strings.Contains(r.err, want) {
			t.Errorf("stderr lacks %q: %s", want, r.err)
		}
	}
}

func TestBrowseJSONListsOneLevelOnly(t *testing.T) {
	s := browseSetup(t)
	r := runIn(t, s, s.proj, "", false, "browse", "--json")
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.err)
	}
	var doc browseDoc
	if err := json.Unmarshal([]byte(r.out), &doc); err != nil {
		t.Fatalf("not one JSON document: %v\n%s", err, r.out)
	}
	if doc.Path != "." || doc.RemoteUser == "" {
		t.Errorf("path %q, remoteUser %q", doc.Path, doc.RemoteUser)
	}
	var names []string
	ignored := map[string]bool{}
	for _, e := range doc.Entries {
		names = append(names, e.Name)
		ignored[e.Name] = e.Ignored
	}
	if strings.Join(names, ",") != "app,node_modules,README.md" {
		t.Errorf("entries %v, want folders first: app,node_modules,README.md", names)
	}
	if !ignored["node_modules"] || ignored["app"] {
		t.Errorf("ignore marks wrong: %v", ignored)
	}
	if strings.Contains(r.out, "web.php") {
		t.Error("a file below the first level was listed")
	}
}

func TestBrowsePlainOfFolderAndFlagsRefused(t *testing.T) {
	s := browseSetup(t)
	r := runIn(t, s, s.proj, "", false, "browse", "app", "--plain")
	if r.code != 0 || !strings.Contains(r.out, "1 folder, 1 file") || strings.Contains(r.out, "\x1b[") {
		t.Fatalf("exit %d, out %q", r.code, r.out)
	}
	both := runIn(t, s, s.proj, "", false, "browse", "--json", "--plain")
	if both.code != 2 || !strings.Contains(both.err, "not both") {
		t.Errorf("--json --plain: exit %d, %s", both.code, both.err)
	}
}

func TestBrowseMissingAndFileErrors(t *testing.T) {
	s := browseSetup(t)
	missing := runIn(t, s, s.proj, "", false, "browse", "nope", "--json")
	if missing.code != 1 || !strings.Contains(missing.err, "not a folder on the server") || strings.Contains(missing.err, "sftpx down") {
		t.Errorf("missing: exit %d, %s", missing.code, missing.err)
	}
	file := runIn(t, s, s.proj, "", false, "browse", "README.md", "--json")
	if file.code != 1 || !strings.Contains(file.err, "sftpx down README.md") {
		t.Errorf("file: exit %d, %s", file.code, file.err)
	}
	outside := runIn(t, s, s.proj, "", false, "browse", "../x", "--json")
	if outside.code != 2 || !strings.Contains(outside.err, "outside the project") {
		t.Errorf("outside: exit %d, %s", outside.code, outside.err)
	}
}

func TestBrowseScriptedQuitDownloadsNothing(t *testing.T) {
	s := browseSetup(t)
	t.Setenv("SFTPX_TEST_BROWSE_KEYS", "q")
	r := runIn(t, s, s.proj, "", false, "browse")
	if r.code != 0 || !strings.Contains(r.out, "--- frame 1 ---") || !strings.Contains(r.out, "download this folder") {
		t.Fatalf("exit %d, out %q", r.code, r.out)
	}
	if _, err := os.Stat(filepath.Join(s.proj, "app")); err == nil {
		t.Error("quit downloaded something")
	}
}

func TestBrowseScriptedDownloadFolderAfterYes(t *testing.T) {
	s := browseSetup(t)
	t.Setenv("SFTPX_TEST_BROWSE_KEYS", "enter D")
	r := runIn(t, s, s.proj, "y\n", true, "browse")
	if r.code != 0 {
		t.Fatalf("exit %d: %s %s", r.code, r.out, r.err)
	}
	if !strings.Contains(r.out, "browse: download") || !strings.Contains(r.out, "stream mode") {
		t.Errorf("no intro or stream plan: %s", r.out)
	}
	if _, err := os.Stat(filepath.Join(s.proj, "app", "routes", "web.php")); err != nil {
		t.Errorf("file did not arrive: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.proj, "README.md")); err == nil {
		t.Error("a file outside the chosen folder arrived")
	}
}

func TestBrowseScriptedDownloadAnsweredNo(t *testing.T) {
	s := browseSetup(t)
	t.Setenv("SFTPX_TEST_BROWSE_KEYS", "enter D")
	r := runIn(t, s, s.proj, "n\n", true, "browse")
	if r.code != 0 || !strings.Contains(r.err+r.out, "cancelled, nothing was changed") {
		t.Fatalf("exit %d: %s %s", r.code, r.out, r.err)
	}
	if _, err := os.Stat(filepath.Join(s.proj, "app")); err == nil {
		t.Error("answer No still downloaded")
	}
}
