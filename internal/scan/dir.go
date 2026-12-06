package scan

import (
	"bytes"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

type DirListing struct {
	User        string
	DirOwner    string
	DirWritable bool
	Truncated   bool
	Entries     []Entry
}

// DirError is a refusal or a cut listing. Kind is one of: missing-root, not-folder, is-file, link, outside,
// denied, cut.
type DirError struct {
	Kind   string
	Detail string
}

func (e *DirError) Error() string {
	if e.Detail != "" {
		return e.Detail
	}
	return e.Kind
}

// ParseDir reads the output of transport.DirScript for the folder dir ("." for the root).
func ParseDir(data []byte, dir string) (DirListing, error) {
	var out DirListing
	sawDir, sawEnd := false, false
	for _, rec := range bytes.Split(data, []byte{0}) {
		if len(rec) == 0 {
			continue
		}
		s := string(rec)
		switch {
		case s == "MISSING":
			return out, &DirError{Kind: "missing-root", Detail: "remote folder does not exist"}
		case s == "NODIR":
			return out, &DirError{Kind: "not-folder", Detail: fmt.Sprintf("not a folder on the server: %s", dir)}
		case s == "FILE":
			return out, &DirError{Kind: "is-file", Detail: fmt.Sprintf("not a folder on the server: %s", dir)}
		case s == "OUT":
			return out, &DirError{Kind: "outside", Detail: fmt.Sprintf("refused: %s leads outside the remote folder", dir)}
		case strings.HasPrefix(s, "LINK\t"):
			link := strings.TrimPrefix(s, "LINK\t")
			return out, &DirError{Kind: "link", Detail: fmt.Sprintf("refused: %s leads through a symbolic link", link)}
		case strings.HasPrefix(s, "DENIED\t"):
			owner := strings.TrimPrefix(s, "DENIED\t")
			return out, &DirError{Kind: "denied", Detail: owner}
		case s == "END":
			sawEnd = true
			continue
		case strings.HasPrefix(s, "USER\t"):
			out.User = strings.TrimPrefix(s, "USER\t")
			continue
		case strings.HasPrefix(s, "DIR\t"):
			f := strings.SplitN(s, "\t", 3)
			if len(f) != 3 {
				return out, fmt.Errorf("unexpected line in the folder listing: %q", s)
			}
			out.DirWritable = f[1] == "w"
			out.DirOwner = f[2]
			sawDir = true
			continue
		case strings.HasPrefix(s, "TRUNC\t"):
			out.Truncated = true
			continue
		}
		f := strings.SplitN(s, "\t", 6)
		if len(f) != 6 || len(f[1]) != 1 {
			return DirListing{}, fmt.Errorf("unexpected line in the folder listing: %q", s)
		}
		size, err := strconv.ParseInt(f[2], 10, 64)
		if err != nil {
			return DirListing{}, fmt.Errorf("bad size in the folder listing: %q", s)
		}
		mtime, err := strconv.ParseFloat(f[3], 64)
		if err != nil {
			return DirListing{}, fmt.Errorf("bad mtime in the folder listing: %q", s)
		}
		p := f[5]
		if dir != "." {
			p = dir + "/" + f[5]
		}
		out.Entries = append(out.Entries, Entry{Path: p, Type: f[1][0], Size: size, Mtime: mtime, Owner: f[4], Writable: f[0] == "w"})
	}
	if !sawEnd || !sawDir {
		return DirListing{}, &DirError{Kind: "cut", Detail: fmt.Sprintf("the listing of %s was cut short", dir)}
	}
	sort.SliceStable(out.Entries, func(i, j int) bool {
		a, b := out.Entries[i], out.Entries[j]
		if (a.Type == 'd') != (b.Type == 'd') {
			return a.Type == 'd'
		}
		la, lb := strings.ToLower(baseName(a.Path)), strings.ToLower(baseName(b.Path))
		if la != lb {
			return la < lb
		}
		return a.Path < b.Path
	})
	return out, nil
}

func baseName(p string) string {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[i+1:]
	}
	return p
}
