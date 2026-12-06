package transport

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckDirCleansAndRefuses(t *testing.T) {
	ok := map[string]string{"": ".", ".": ".", "a/b": "a/b", "a//b": "a/b", "./a": "a", "a/": "a", "a/..": "."}
	for in, want := range ok {
		got, err := CheckDir(in)
		if err != nil || got != want {
			t.Errorf("CheckDir(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"../x", "a/../..", "/abs", "a\x00b", ".."} {
		if got, err := CheckDir(in); err == nil {
			t.Errorf("CheckDir(%q) = %q, want an error", in, got)
		}
	}
}

func TestDirScriptHasNoPlaceholderLeft(t *testing.T) {
	s, err := DirScript("/x", "a", 5)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"@ROOT@", "@DIR@", "@MAX@", "@MAX1@"} {
		if strings.Contains(s, p) {
			t.Errorf("placeholder %s left in the script", p)
		}
	}
	if _, err := DirScript("/x", "a", 0); err == nil {
		t.Error("cap 0 must be refused")
	}
}

func listDir(t *testing.T, root, dir string, max int) (string, int) {
	t.Helper()
	script, err := DirScript(root, dir, max)
	if err != nil {
		t.Fatal(err)
	}
	out, errText, code := runScript(t, script, nil)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errText)
	}
	return out, code
}

func TestDirScriptListsOneLevelWithOddNames(t *testing.T) {
	sandboxEnv(t)
	root := t.TempDir()
	for _, name := range []string{"a b", "q'uote", "$(touch pwned)", "-dash", "ü-日本", "tab\tname", "nl\nname"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(root, "sub", "deeper"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "sub", "nested.txt"), []byte("n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, _ := listDir(t, root, ".", MaxDirEntries)
	if strings.Contains(out, "nested.txt") {
		t.Error("a file below the first level was listed")
	}
	for _, want := range []string{"a b", "q'uote", "$(touch pwned)", "-dash", "ü-日本", "tab\tname", "nl\nname", "sub"} {
		if !strings.Contains(out, want) {
			t.Errorf("name %q missing from the listing", want)
		}
	}
	if !strings.HasSuffix(out, "END\x00") {
		t.Errorf("listing does not end with END: %q", out[max(0, len(out)-20):])
	}
	noPwned(t, root)
}

func TestDirScriptRefusals(t *testing.T) {
	sandboxEnv(t)
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "f.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(root, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{"missing": "NODIR", "f.txt": "FILE", "link/x": "LINK"}
	for dir, want := range cases {
		out, _ := listDir(t, root, dir, MaxDirEntries)
		if !strings.Contains(out, want) {
			t.Errorf("dir %q: output %q, want a %s record", dir, out, want)
		}
		if strings.Contains(out, "END") {
			t.Errorf("dir %q: a refusal must not end with END", dir)
		}
	}
	gone := filepath.Join(t.TempDir(), "gone")
	out, _ := listDir(t, gone, ".", MaxDirEntries)
	if !strings.Contains(out, "MISSING") {
		t.Errorf("missing root: output %q", out)
	}
}

func TestDirScriptTruncates(t *testing.T) {
	sandboxEnv(t)
	root := t.TempDir()
	for _, n := range []string{"a", "b", "c"} {
		if err := os.WriteFile(filepath.Join(root, n), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out, _ := listDir(t, root, ".", 2)
	if !strings.Contains(out, "TRUNC\t2\x00") {
		t.Errorf("no TRUNC record: %q", out)
	}
	out, _ = listDir(t, root, ".", 3)
	if strings.Contains(out, "TRUNC") {
		t.Errorf("TRUNC with exactly max entries: %q", out)
	}
}

func TestDirScriptDeniedFolder(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every folder")
	}
	sandboxEnv(t)
	root := t.TempDir()
	locked := filepath.Join(root, "locked")
	if err := os.Mkdir(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o755) })
	out, _ := listDir(t, root, "locked", MaxDirEntries)
	if !strings.Contains(out, "DENIED\t") {
		t.Errorf("mode 000 folder: output %q, want DENIED", out)
	}
}
