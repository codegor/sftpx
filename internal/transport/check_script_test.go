package transport

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func checkRequest(t *testing.T, paths []string) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := WriteCheckHeader(&buf, paths); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func recordsOf(recs []Record, kind string) []Record {
	var out []Record
	for _, r := range recs {
		if r.Kind == kind {
			out = append(out, r)
		}
	}
	return out
}

func TestCheckScriptKindsAndAbsent(t *testing.T) {
	sandboxEnv(t)
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "f.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("f.txt", filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := runScript(t, CheckScript(root), checkRequest(t, []string{"f.txt", "dir", "link", "missing.txt"}))
	recs := parseRecords(stderr)
	if code != 0 || stdout != "" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	kinds := map[string]string{}
	for _, r := range recordsOf(recs, "ST") {
		if len(r.Fields) != 4 {
			t.Fatalf("ST record %#v", r)
		}
		kinds[r.Fields[3]] = r.Fields[0]
	}
	want := map[string]string{"f.txt": "f", "dir": "d", "link": "l"}
	for p, k := range want {
		if kinds[p] != k {
			t.Errorf("%s: kind %q, want %q (all: %v)", p, kinds[p], k, kinds)
		}
	}
	if abs := recordsOf(recs, "ABSENT"); len(abs) != 1 || abs[0].Fields[0] != "missing.txt" {
		t.Errorf("ABSENT records %#v", abs)
	}
	if end := recordsOf(recs, "END"); len(end) != 1 || end[0].Fields[0] != "4" {
		t.Errorf("END records %#v", end)
	}
	if len(recordsOf(recs, "ST")) != 3 {
		t.Errorf("ST records %d, want 3", len(recordsOf(recs, "ST")))
	}
}

func TestCheckScriptOddNamesAreDataAndNothingRuns(t *testing.T) {
	home, tmp := sandboxEnv(t)
	root := t.TempDir()
	names := []string{
		"a b.txt",
		"it's.txt",
		`say "hi".txt`,
		"$(touch pwned).txt",
		"`touch pwned2`.txt",
		"a[$(touch pwned3)].txt",
		"-dash.txt",
		"ünï 日本.txt",
		"tab\there.txt",
		"new\nline.txt",
	}
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(root, n), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	stdout, stderr, code := runScript(t, CheckScript(root), checkRequest(t, names))
	recs := parseRecords(stderr)
	if code != 0 || stdout != "" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	seen := map[string]bool{}
	for _, r := range recordsOf(recs, "ST") {
		if len(r.Fields) == 4 && r.Fields[0] == "f" {
			seen[r.Fields[3]] = true
		}
	}
	for _, n := range names {
		if !seen[n] {
			t.Errorf("%q not reported as a regular file", n)
		}
	}
	if len(recordsOf(recs, "ABSENT")) != 0 {
		t.Errorf("present names reported absent: %#v", recordsOf(recs, "ABSENT"))
	}
	noPwned(t, ".", root, filepath.Dir(root), tmp, home)
}

func TestCheckScriptMissingRootGivesROOT(t *testing.T) {
	sandboxEnv(t)
	missing := filepath.Join(t.TempDir(), "no-such-folder")
	_, stderr, code := runScript(t, CheckScript(missing), checkRequest(t, []string{"a.txt"}))
	if code != 3 {
		t.Fatalf("exit %d, want 3", code)
	}
	if len(recordsOf(parseRecords(stderr), "ROOT")) != 1 {
		t.Fatalf("no ROOT record in %q", stderr)
	}
}

func TestCheckScriptBadHeaderExitsFour(t *testing.T) {
	sandboxEnv(t)
	root := t.TempDir()
	_, stderr, code := runScript(t, CheckScript(root), []byte("x\n"))
	if code != 4 {
		t.Fatalf("exit %d, want 4", code)
	}
	if len(recordsOf(parseRecords(stderr), "END")) != 0 {
		t.Fatal("a bad header still ends with END")
	}
}
