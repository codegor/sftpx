package state

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestManifestRoundTrip(t *testing.T) {
	root := t.TempDir()
	m := NewManifest()
	m.Set("b.txt", Rec{Size: 3, Mtime: 1700000000.5})
	m.Set("a\tb.txt", Rec{Size: 1, Mtime: 10})
	m.Set("bad\nname", Rec{Size: 9})
	if err := m.Save(root); err != nil {
		t.Fatal(err)
	}
	back, err := LoadManifest(root)
	if err != nil {
		t.Fatal(err)
	}
	if r, ok := back.Get("b.txt"); !ok || r != (Rec{Size: 3, Mtime: 1700000000.5}) {
		t.Errorf("b.txt: %v %v", r, ok)
	}
	if _, ok := back.Get("a\tb.txt"); !ok {
		t.Errorf("path with a tab was lost")
	}
	if _, ok := back.Get("bad\nname"); ok {
		t.Errorf("path with a newline was recorded")
	}
	data, err := os.ReadFile(filepath.Join(root, ".sftpx", "manifest"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(data), "# sftpx manifest 1\n") {
		t.Errorf("header: %q", data)
	}
	entries, _ := os.ReadDir(filepath.Join(root, ".sftpx"))
	if len(entries) != 1 {
		t.Errorf("save left temp files: %v", entries)
	}
}

func TestManifestMissingAndBadLines(t *testing.T) {
	root := t.TempDir()
	m, err := LoadManifest(root)
	if err != nil || len(m.recs) != 0 {
		t.Fatalf("missing file: %v %v", m, err)
	}
	dir := filepath.Join(root, ".sftpx")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	content := "# sftpx manifest 1\nnot a record\n5\t100\tok.txt\nx\t1\tbad.txt\n"
	if err := os.WriteFile(filepath.Join(dir, "manifest"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err = LoadManifest(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Get("ok.txt"); !ok || len(m.recs) != 1 {
		t.Errorf("records %v", m.recs)
	}
}

func TestClearConflicts(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".sftpx")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "conflicts")
	lines := "2026-01-01T00:00:00Z a.txt\n2026-01-01T00:00:00Z a.txt.bak\n2026-01-01T00:00:00Z dir/x\n"
	if err := os.WriteFile(file, []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := ListConflicts(root); !reflect.DeepEqual(got, []string{"a.txt", "a.txt.bak", "dir/x"}) {
		t.Errorf("list %v", got)
	}
	if err := ClearConflicts(root, []string{"a.txt"}); err != nil {
		t.Fatal(err)
	}
	if got := ListConflicts(root); !reflect.DeepEqual(got, []string{"a.txt.bak", "dir/x"}) {
		t.Errorf("after clearing a.txt: %v", got)
	}
	if err := ClearConflicts(root, []string{"a.txt.bak", "dir/x"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("empty conflicts file was kept: %v", err)
	}
	if err := ClearConflicts(root, []string{"a.txt"}); err != nil {
		t.Errorf("missing file is an error: %v", err)
	}
}
