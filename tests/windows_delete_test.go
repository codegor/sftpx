package tests

import (
	"path/filepath"
	"strings"
	"testing"
)

// A case clash with --delete: the local file must survive, neither deleted nor replaced.
func TestWindowsDeleteKeepsClashingLocalFile(t *testing.T) {
	needWindows(t)
	s := newSandbox(t)
	s.initProject(t)
	const base = 1700000000
	putFile(t, filepath.Join(s.remote, "A.txt"), "remote A", base)
	putFile(t, filepath.Join(s.remote, "zz.txt"), "zz", base)
	putFile(t, filepath.Join(s.proj, "a.txt"), "LOCAL precious", base)

	r := s.run(t, s.proj, "down", "--delete", "-y")
	expectCode(t, r, 1)
	if !strings.Contains(r.err, "case clash: A.txt and a.txt") {
		t.Errorf("stderr: %s", r.err)
	}
	got := tree(t, s.proj)
	if got["a.txt"] != "LOCAL precious" {
		t.Errorf("local file lost or replaced: %q", got["a.txt"])
	}
	if got["zz.txt"] != "zz" {
		t.Errorf("other file did not arrive: %v", got)
	}
}

func TestWindowsDeleteKeepsClashingLocalFolderFile(t *testing.T) {
	needWindows(t)
	s := newSandbox(t)
	s.initProject(t)
	const base = 1700000000
	putFile(t, filepath.Join(s.remote, "Dir", "x"), "remote x", base)
	putFile(t, filepath.Join(s.remote, "zz.txt"), "zz", base)
	putFile(t, filepath.Join(s.proj, "dir", "x"), "LOCAL x", base)

	r := s.run(t, s.proj, "down", "--delete", "-y")
	expectCode(t, r, 1)
	if !strings.Contains(r.err, "case clash: Dir/x and dir/x") {
		t.Errorf("stderr: %s", r.err)
	}
	got := tree(t, s.proj)
	if got["dir/x"] != "LOCAL x" {
		t.Errorf("local file lost or replaced: %q", got["dir/x"])
	}
	if got["zz.txt"] != "zz" {
		t.Errorf("other file did not arrive: %v", got)
	}
}
