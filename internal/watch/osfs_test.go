package watch

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOSFSStatAbsentPathsAreNotErrors(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "x"), []byte("file"), 0o644); err != nil {
		t.Fatal(err)
	}
	fs := OSFS{Root: root}
	for _, rel := range []string{"missing", "missing/deeper", "x/below-a-file"} {
		en, here, err := fs.Stat(rel)
		if err != nil || here {
			t.Errorf("Stat(%q) = %+v, %v, %v: want absent and no error", rel, en, here, err)
		}
	}
	en, here, err := fs.Stat("x")
	if err != nil || !here || en.Type != 'f' || en.Size != 4 {
		t.Fatalf("Stat(x) = %+v, %v, %v", en, here, err)
	}
}
