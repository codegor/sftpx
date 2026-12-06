package scan

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"sftpx/internal/ignore"
)

type Entry struct {
	Path     string
	Type     byte
	Size     int64
	Mtime    float64
	Owner    string
	Writable bool
}

type Listing struct {
	User         string
	Missing      bool
	State        string
	RootWritable bool
	RootOwner    string
	Entries      []Entry
}

func Local(root string, m *ignore.Matcher) ([]Entry, error) {
	return LocalProgress(root, m, nil)
}

// LocalProgress is Local that reports the number of entries found so far after each one (nil: no report).
func LocalProgress(root string, m *ignore.Matcher, progress func(n int)) ([]Entry, error) {
	var out []Entry
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if p == root {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		isDir := d.IsDir()
		if m.Match(rel, isDir) {
			if isDir {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		e := Entry{Path: rel, Size: info.Size(), Mtime: mtimeOf(info)}
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			e.Type = 'l'
		case isDir:
			e.Type = 'd'
		case info.Mode().IsRegular():
			e.Type = 'f'
		default:
			return nil
		}
		out = append(out, e)
		if progress != nil {
			progress(len(out))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

func mtimeOf(info fs.FileInfo) float64 {
	t := info.ModTime()
	return float64(t.Unix()) + float64(t.Nanosecond())/1e9
}

func ParseRemote(data []byte, m *ignore.Matcher) (Listing, error) {
	var l Listing
	for _, rec := range bytes.Split(data, []byte{0}) {
		if len(rec) == 0 {
			continue
		}
		s := string(rec)
		if s == "MISSING" {
			l.Missing = true
			l.State = "missing"
			continue
		}
		if user, ok := strings.CutPrefix(s, "USER\t"); ok {
			l.User = user
			continue
		}
		if state, ok := strings.CutPrefix(s, "STATE\t"); ok {
			l.State = state
			continue
		}
		if root, ok := strings.CutPrefix(s, "ROOT\t"); ok {
			w, owner, _ := strings.Cut(root, "\t")
			l.RootWritable = w == "w"
			l.RootOwner = owner
			continue
		}
		f := strings.SplitN(s, "\t", 6)
		if len(f) != 6 || len(f[1]) != 1 {
			return Listing{}, fmt.Errorf("unexpected line in the remote listing: %q", s)
		}
		size, err := strconv.ParseInt(f[2], 10, 64)
		if err != nil {
			return Listing{}, fmt.Errorf("bad size in the remote listing: %q", s)
		}
		mtime, err := strconv.ParseFloat(f[3], 64)
		if err != nil {
			return Listing{}, fmt.Errorf("bad mtime in the remote listing: %q", s)
		}
		typ := f[1][0]
		if m.Match(f[5], typ == 'd') {
			continue
		}
		l.Entries = append(l.Entries, Entry{Path: f[5], Type: typ, Size: size, Mtime: mtime, Owner: f[4], Writable: f[0] == "w"})
	}
	sort.Slice(l.Entries, func(i, j int) bool { return l.Entries[i].Path < l.Entries[j].Path })
	return l, nil
}
