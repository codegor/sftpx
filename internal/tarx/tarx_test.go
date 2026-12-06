package tarx

import (
	"archive/tar"
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestWriteAndExtractRoundTrip(t *testing.T) {
	src := t.TempDir()
	dst := t.TempDir()
	names := map[string]string{"a b.txt": "alpha", "dir/it's.txt": "bravo", "ü.txt": ""}
	var files []File
	want := map[string]Want{}
	for name, content := range names {
		local := filepath.Join(src, filepath.Base(name))
		if err := os.WriteFile(local, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		files = append(files, File{Path: name, Local: local, Size: int64(len(content)), Mtime: 1700000000})
		want[name] = Want{}
	}
	var buf bytes.Buffer
	if _, err := WriteStream(&buf, files, Progress{}); err != nil {
		t.Fatal(err)
	}
	got, errs, err := Extract(&buf, dst, want, "linux", ReadProgress{})
	if err != nil || len(errs) != 0 || len(got) != len(names) {
		t.Fatalf("extract: got %d files, errs %v, err %v", len(got), errs, err)
	}
	for name, content := range names {
		p := filepath.Join(dst, filepath.FromSlash(name))
		data, err := os.ReadFile(p)
		if err != nil || string(data) != content {
			t.Errorf("%s: %q, %v", name, data, err)
		}
		info, err := os.Stat(p)
		if err != nil || info.ModTime().Unix() != 1700000000 {
			t.Errorf("%s: mtime not set (%v)", name, err)
		}
	}
}

func TestExtractRefusesUnsafeNames(t *testing.T) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	names := []string{"../x", "/abs", "C:/x", "ok.txt"}
	want := map[string]Want{}
	for _, name := range names {
		want[name] = Want{}
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Size: 1, Mode: 0o644}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	got, errs, err := Extract(&buf, dst, want, "linux", ReadProgress{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Path != "ok.txt" {
		t.Errorf("got %v", got)
	}
	if len(errs) != 3 {
		t.Errorf("want 3 refused names, got %v", errs)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dst), "x")); err == nil {
		t.Errorf("a name with .. escaped the target folder")
	}
}

func TestInvalidWindowsName(t *testing.T) {
	for _, bad := range []string{"a:b.txt", "CON", "x.", "aux.log", "COM1", "lpt9.txt", `q"x`} {
		if InvalidWindowsName(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	for _, good := range []string{"a.txt", "dir/ok.txt", "CONSOLE.txt", "COM10.txt"} {
		if err := InvalidWindowsName(good); err != nil {
			t.Errorf("%q refused: %v", good, err)
		}
	}
}

func TestWriteStreamReportsUnreadableFile(t *testing.T) {
	var buf bytes.Buffer
	files := []File{{Path: "gone.txt", Local: filepath.Join(t.TempDir(), "missing"), Size: 1}}
	skipped, err := WriteStream(&buf, files, Progress{})
	if err != nil || len(skipped) != 1 || skipped[0].Path != "gone.txt" {
		t.Errorf("skipped %v, err %v", skipped, err)
	}
}

func TestExtractRefusesFileBelowLinkedFolder(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "app")); err != nil {
		t.Skipf("cannot create a symlink here: %v", err)
	}
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, name := range []string{"app/x.txt", "ok/y.txt"} {
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Size: 1, Mode: 0o644}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	want := map[string]Want{"app/x.txt": {}, "ok/y.txt": {}}
	got, errs, err := Extract(&buf, root, want, "linux", ReadProgress{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Path != "ok/y.txt" {
		t.Errorf("got %v", got)
	}
	if len(errs) != 1 || errs[0].Path != "app/x.txt" {
		t.Errorf("errs %v", errs)
	}
	if _, err := os.Stat(filepath.Join(outside, "x.txt")); err == nil {
		t.Errorf("file was written through the link")
	}
}
