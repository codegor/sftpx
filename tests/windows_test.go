package tests

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"sftpx/internal/transport"
)

// needWindows skips the tests that only make sense on Windows. They run from the build pass as a
// compiled binary on a Windows machine.
func needWindows(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "windows" {
		t.Skip("Windows only")
	}
}

func TestWindowsRoundTripSpacesAndNonASCII(t *testing.T) {
	needWindows(t)
	s := newSandbox(t)
	s.initProject(t)
	const base = 1700000000
	names := []string{"a b.txt", "ü-日本.txt", "dir x/sub y/c d.txt"}
	for i, n := range names {
		putFile(t, filepath.Join(s.proj, n), "content of "+n, base+int64(i))
	}
	before := tree(t, s.proj)

	expectCode(t, s.run(t, s.proj, "up"), 0)
	for _, n := range names {
		if err := os.Remove(filepath.Join(s.proj, n)); err != nil {
			t.Fatal(err)
		}
	}
	expectCode(t, s.run(t, s.proj, "down"), 0)
	if got := tree(t, s.proj); !reflect.DeepEqual(got, before) {
		t.Fatalf("local tree after down: %v, want %v", got, before)
	}
	for i, n := range names {
		if m := mtimeOf(t, filepath.Join(s.proj, n)); m != base+int64(i) {
			t.Errorf("%s: mtime %d", n, m)
		}
	}
	expectCode(t, s.run(t, s.proj, "diff"), 0)
}

func TestWindowsDownNameWithColonWarns(t *testing.T) {
	needWindows(t)
	bash, err := transport.FindBash()
	if err != nil {
		t.Fatal(err)
	}
	s := newSandbox(t)
	s.initProject(t)
	putFile(t, filepath.Join(s.remote, "ok.txt"), "ok", 1700000000)
	touch := exec.Command(bash, "-c", `touch "a:b.txt"`)
	touch.Dir = s.remote
	if err := touch.Run(); err != nil {
		t.Skip("this bash cannot create a name with a colon:", err)
	}
	check := exec.Command(bash, "-c", `test -e "a:b.txt"`)
	check.Dir = s.remote
	if err := check.Run(); err != nil {
		t.Skip("this bash cannot create a name with a colon")
	}

	r := s.run(t, s.proj, "down")
	expectCode(t, r, 1)
	if !strings.Contains(r.err, "invalid name") {
		t.Errorf("stderr: %s", r.err)
	}
	if got := tree(t, s.proj); got["ok.txt"] != "ok" {
		t.Errorf("other file did not arrive: %v", got)
	}
}

func TestWindowsCaseClashAgainstLocalFileWarns(t *testing.T) {
	needWindows(t)
	s := newSandbox(t)
	s.initProject(t)
	const base = 1700000000
	putFile(t, filepath.Join(s.remote, "A.txt"), "remote A", base)
	putFile(t, filepath.Join(s.remote, "zz.txt"), "zz", base)
	putFile(t, filepath.Join(s.proj, "a.txt"), "local a", base)

	r := s.run(t, s.proj, "down", "-y")
	expectCode(t, r, 1)
	if !strings.Contains(r.err, "case clash: A.txt and a.txt") {
		t.Errorf("stderr: %s", r.err)
	}
	got := tree(t, s.proj)
	if got["a.txt"] != "local a" {
		t.Errorf("local file was overwritten: %q", got["a.txt"])
	}
	if got["zz.txt"] != "zz" {
		t.Errorf("other file did not arrive: %v", got)
	}
}

func TestWindowsDownOverReadOnlyFileIsPermission(t *testing.T) {
	needWindows(t)
	s := newSandbox(t)
	s.initProject(t)
	const base = 1700000000
	local := filepath.Join(s.proj, "ro.txt")
	putFile(t, local, "local", base)
	if err := os.Chmod(local, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(local, 0o644) })
	putFile(t, filepath.Join(s.remote, "ro.txt"), "remote", base+100)
	putFile(t, filepath.Join(s.remote, "other.txt"), "other", base)

	r := s.run(t, s.proj, "down", "-f", "-y")
	expectCode(t, r, 1)
	if !strings.Contains(r.err, "! PERMISSION ro.txt") {
		t.Errorf("stderr: %s", r.err)
	}
	if got := tree(t, s.proj); got["other.txt"] != "other" {
		t.Errorf("other file did not arrive: %v", got)
	}
}
