package tarx

import (
	"archive/tar"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestWriteStreamShrunkFileIsErrChanged(t *testing.T) {
	local := filepath.Join(t.TempDir(), "s.txt")
	if err := os.WriteFile(local, []byte("abc"), 0o644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	_, err := WriteStream(&buf, []File{{Path: "s.txt", Local: local, Size: 10, Mtime: 1700000000}}, Progress{})
	var changed *ErrChanged
	if !errors.As(err, &changed) || changed.Path != "s.txt" {
		t.Fatalf("err %v, want ErrChanged for s.txt", err)
	}
}

func TestExtractTruncatedMemberIsAnErrorAndLeavesNoFile(t *testing.T) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "cut.txt", Size: 10, Mode: 0o644}); err != nil {
		t.Fatal(err)
	}
	tw.Write([]byte("abc"))
	dst := t.TempDir()
	got, _, err := Extract(&buf, dst, map[string]Want{"cut.txt": {}}, "linux", ReadProgress{})
	if err == nil {
		t.Fatal("a member cut short was not an error")
	}
	if len(got) != 0 {
		t.Errorf("got %v", got)
	}
	for _, name := range []string{"cut.txt", ".cut.txt.sftpx-part"} {
		if _, err := os.Stat(filepath.Join(dst, name)); err == nil {
			t.Errorf("%s is left behind", name)
		}
	}
}

func TestExtractStreamCutBetweenMembersIsAnError(t *testing.T) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "a.txt", Size: 3, Mode: 0o644}); err != nil {
		t.Fatal(err)
	}
	tw.Write([]byte("abc"))
	tw.Flush()
	dst := t.TempDir()
	got, _, err := Extract(&buf, dst, map[string]Want{"a.txt": {}, "b.txt": {}}, "linux", ReadProgress{})
	if err == nil {
		t.Fatal("a stream with no end marker was not an error")
	}
	if len(got) != 1 || got[0].Path != "a.txt" {
		t.Errorf("got %v, want a.txt written before the cut", got)
	}
}

func TestExtractEmptyStreamIsNotAnError(t *testing.T) {
	got, errs, err := Extract(bytes.NewReader(nil), t.TempDir(), map[string]Want{"a.txt": {}}, "linux", ReadProgress{})
	if err != nil || len(got) != 0 || len(errs) != 0 {
		t.Errorf("got %v, errs %v, err %v", got, errs, err)
	}
}

func TestExtractSetsModeOnLinuxOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes are not set on Windows")
	}
	build := func() *bytes.Buffer {
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "m.txt", Size: 1, Mode: 0o751}); err != nil {
			t.Fatal(err)
		}
		tw.Write([]byte("x"))
		tw.Close()
		return &buf
	}

	linuxDst := t.TempDir()
	if _, _, err := Extract(build(), linuxDst, map[string]Want{"m.txt": {}}, "linux", ReadProgress{}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(linuxDst, "m.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o751 {
		t.Errorf("linux client: mode %v, want 0751", info.Mode().Perm())
	}

	winDst := t.TempDir()
	if _, _, err := Extract(build(), winDst, map[string]Want{"m.txt": {}}, "windows", ReadProgress{}); err != nil {
		t.Fatal(err)
	}
	info, err = os.Stat(filepath.Join(winDst, "m.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o111 != 0 || info.Mode().Perm() == 0o751 {
		t.Errorf("windows client: mode %v, want no mode from the archive", info.Mode().Perm())
	}
}
