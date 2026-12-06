package scan

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"sftpx/internal/ignore"
)

// A watch scans while the user creates and deletes files: a path that vanishes during the walk is skipped.
func TestLocalSkipsPathsThatVanishDuringTheWalk(t *testing.T) {
	root := t.TempDir()
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			name := filepath.Join(root, fmt.Sprintf("churn-%d.txt", i%50))
			os.WriteFile(name, []byte("x"), 0o644)
			os.Remove(name)
		}
	}()
	defer func() {
		close(stop)
		<-done
	}()
	m := ignore.New(nil)
	for i := 0; i < 200; i++ {
		if _, err := Local(root, m); err != nil {
			t.Fatalf("scan %d failed while files came and went: %v", i, err)
		}
	}
}
