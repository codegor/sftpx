package watch

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"sftpx/internal/ignore"
	"sftpx/internal/scan"
)

// OSFS is the real local side of the engine.
type OSFS struct {
	Root    string
	Matcher *ignore.Matcher
}

func (f OSFS) Scan() ([]scan.Entry, error) {
	return scan.Local(f.Root, f.Matcher)
}

func (f OSFS) Stat(rel string) (scan.Entry, bool, error) {
	info, err := os.Lstat(filepath.Join(f.Root, filepath.FromSlash(rel)))
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return scan.Entry{}, false, nil
	}
	if err != nil {
		return scan.Entry{}, false, err
	}
	t := info.ModTime()
	e := scan.Entry{Path: rel, Size: info.Size(), Mtime: float64(t.Unix()) + float64(t.Nanosecond())/1e9}
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		e.Type = 'l'
	case info.IsDir():
		e.Type = 'd'
	case info.Mode().IsRegular():
		e.Type = 'f'
	default:
		e.Type = 'o'
	}
	return e, true, nil
}
