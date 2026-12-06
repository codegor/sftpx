package cli

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"sftpx/internal/proj"
)

func TestPruneKeepsAMissingStateThatIsNotAGoneFolder(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if pruneable(proj.Info{State: "missing", Path: filepath.Join(file, "project")}) {
		t.Fatal("prune would drop a project under a file, which is not a gone folder")
	}
}

func TestPruneKeepsAnEntryOnAMissingDrive(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("drive letters exist on windows only")
	}
	letter, ok := unusedDriveLetter()
	if !ok {
		t.Skip("every drive letter from F to Z is in use")
	}
	if pruneable(proj.Info{State: "missing", Path: letter + `:\proj`}) {
		t.Fatalf("prune would drop a project on drive %s:, which is not there", letter)
	}
}

func unusedDriveLetter() (string, bool) {
	for c := 'Z'; c >= 'F'; c-- {
		letter := string(c)
		if _, err := os.Stat(letter + `:\`); errors.Is(err, fs.ErrNotExist) {
			return letter, true
		}
	}
	return "", false
}

func TestPruneDropsAGoneFolder(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "gone")
	if !pruneable(proj.Info{State: "missing", Path: gone}) {
		t.Fatal("a missing folder that does not exist must be pruned")
	}
	if pruneable(proj.Info{State: "running", Path: gone}) {
		t.Fatal("prune must never drop a project that is not missing")
	}
}

func TestPruneDropsAGoneFolderUnderAGoneParent(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "a", "b")
	if !pruneable(proj.Info{State: "missing", Path: gone}) {
		t.Fatal("a missing folder whose parents are gone too must be pruned")
	}
}
