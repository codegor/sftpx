package xfer

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"

	"sftpx/internal/compare"
	"sftpx/internal/scan"
	"sftpx/internal/state"
	"sftpx/internal/tarx"
)

type Direction string

const (
	Up   Direction = "up"
	Down Direction = "down"
)

type Options struct {
	Dir    Direction
	Force  bool
	All    bool
	Delete bool
	TolSec float64
	Scopes []string
	User   string
	GOOS   string
}

type Item struct {
	Path   string
	Size   int64
	Mtime  float64
	Reason string
}

type Warning struct {
	Path    string
	Kind    string
	Text    string
	Owner   string
	Culprit string
}

type Plan struct {
	Dir       Direction
	User      string
	GOOS      string
	FileMode  string
	DirMode   string
	Mode      string
	All       bool
	Send      []Item
	Skip      []Item
	Delete    []Item
	Dirs      []string
	RmDirs    []string
	Warn      []Warning
	Same      int
	SameItems []Item
	OtherSide int
}

var ErrEmptySource = errors.New("empty source")

type EmptySourceError struct {
	Scopes []string
	Count  int
}

func (e *EmptySourceError) Error() string {
	return fmt.Sprintf("nothing in %s on this side, --delete would remove all %d files on the other side", strings.Join(e.Scopes, ", "), e.Count)
}

func (e *EmptySourceError) Is(target error) bool {
	return target == ErrEmptySource
}

// InScope reports whether path is one of scopes or below one of them. "." is the whole project.
func InScope(path string, scopes []string) bool {
	if len(scopes) == 0 {
		return true
	}
	for _, s := range scopes {
		if s == "." || path == s || strings.HasPrefix(path, s+"/") {
			return true
		}
	}
	return false
}

// BuildPlan decides what moves, without any I/O. local is the local scan, remote the listing of the
// target, man the manifest, open the open conflicts. Only the empty-source guard returns an error.
func BuildPlan(local []scan.Entry, remote scan.Listing, man *state.Manifest, open []string, o Options) (Plan, error) {
	scopes := o.Scopes
	if len(scopes) == 0 {
		scopes = []string{"."}
	}
	localIn := filterScope(local, scopes)
	remoteIn := filterScope(remote.Entries, scopes)
	src, tgt := localIn, remoteIn
	if o.Dir == Down {
		src, tgt = remoteIn, localIn
	}

	stream := false
	if o.Dir == Up {
		stream = remote.State == "missing" || remote.State == "empty"
	} else {
		stream = countType(localIn, 'f') == 0
	}

	if o.Delete && !o.Force && countType(src, 'f') == 0 {
		if n := countType(tgt, 'f'); n > 0 {
			return Plan{}, &EmptySourceError{Scopes: scopes, Count: n}
		}
	}

	b := &builder{o: o, remote: remote, man: man, open: open, local: local}
	b.p = Plan{Dir: o.Dir, User: o.User, GOOS: o.GOOS, Mode: "compare", All: o.All}
	if stream {
		b.p.Mode = "stream"
	}
	allReason := "all"
	if stream {
		allReason = "new"
	}
	b.dirs = map[string]scan.Entry{}
	b.links = map[string]bool{}
	for _, e := range remote.Entries {
		switch e.Type {
		case 'd':
			b.dirs[e.Path] = e
		case 'l':
			b.links[e.Path] = true
		}
	}

	for _, r := range compare.Compare(localIn, remoteIn, o.TolSec) {
		if r.Status == compare.Skipped {
			continue
		}
		b.row(r, allReason)
	}

	if o.GOOS == "windows" && o.Dir == Down {
		b.windowsNames(remote.Entries)
	}
	b.folders(src, tgt)
	sortItems(b.p.Send)
	sortItems(b.p.Skip)
	sortItems(b.p.Delete)
	sort.Slice(b.p.Warn, func(i, j int) bool { return b.p.Warn[i].Path < b.p.Warn[j].Path })
	return b.p, nil
}

type builder struct {
	o      Options
	remote scan.Listing
	man    *state.Manifest
	open   []string
	local  []scan.Entry
	dirs   map[string]scan.Entry
	links  map[string]bool
	p      Plan
}

func (b *builder) row(r compare.Row, allReason string) {
	srcE, tgtE := r.Local, r.Remote
	srcNewer, tgtNewer := compare.LocalNewer, compare.RemoteNewer
	onlyTarget := "only on the server"
	if b.o.Dir == Down {
		srcE, tgtE = r.Remote, r.Local
		srcNewer, tgtNewer = compare.RemoteNewer, compare.LocalNewer
		onlyTarget = "only on this side"
	}
	if b.o.All {
		if srcE != nil {
			b.send(Item{Path: r.Path, Size: srcE.Size, Mtime: srcE.Mtime, Reason: allReason}, tgtE)
		} else {
			b.p.OtherSide++
		}
		return
	}
	switch {
	case srcE != nil && tgtE == nil:
		b.send(Item{Path: r.Path, Size: srcE.Size, Mtime: srcE.Mtime, Reason: "new"}, nil)
	case srcE == nil && tgtE != nil:
		if b.o.Delete {
			b.p.Delete = append(b.p.Delete, Item{Path: r.Path, Size: tgtE.Size, Mtime: tgtE.Mtime, Reason: onlyTarget})
		} else {
			b.p.OtherSide++
		}
	case r.Status == compare.Same:
		b.p.Same++
		b.p.SameItems = append(b.p.SameItems, Item{Path: r.Path, Size: r.Remote.Size, Mtime: r.Remote.Mtime})
	case r.Status == srcNewer || r.Status == compare.SizeDiffers:
		it := Item{Path: r.Path, Size: srcE.Size, Mtime: srcE.Mtime, Reason: r.Status}
		if b.conflict(r.Path, tgtE) {
			if !b.o.Force {
				b.p.Skip = append(b.p.Skip, Item{Path: r.Path, Size: srcE.Size, Mtime: srcE.Mtime, Reason: "conflict"})
				return
			}
			it.Reason += ", overwrites a conflict"
		}
		b.send(it, tgtE)
	case r.Status == tgtNewer:
		it := Item{Path: r.Path, Size: srcE.Size, Mtime: srcE.Mtime, Reason: r.Status}
		if !b.o.Force {
			b.p.Skip = append(b.p.Skip, it)
			return
		}
		it.Reason = "overwrites " + r.Status
		b.send(it, tgtE)
	}
}

// conflict: the path is open in .sftpx/conflicts, or the target changed since the last sync (manifest).
func (b *builder) conflict(path string, tgt *scan.Entry) bool {
	if slices.Contains(b.open, path) {
		return true
	}
	m, ok := b.man.Get(path)
	if !ok || tgt == nil {
		return false
	}
	return tgt.Size != m.Size || math.Abs(tgt.Mtime-m.Mtime) > b.o.TolSec
}

// send adds an item to Send, or to Warn when the target side cannot take it (upload only).
func (b *builder) send(it Item, tgt *scan.Entry) {
	if b.o.Dir == Up && b.remote.State != "missing" {
		if w, bad := b.upWarn(it.Path, tgt); bad {
			b.p.Warn = append(b.p.Warn, w)
			return
		}
	}
	b.p.Send = append(b.p.Send, it)
}

func (b *builder) upWarn(path string, tgt *scan.Entry) (Warning, bool) {
	user := b.remote.User
	for dir := parentOf(path); dir != "."; dir = parentOf(dir) {
		if b.links[dir] {
			return Warning{Path: path, Kind: "link in path", Culprit: dir,
				Text: fmt.Sprintf("link in path: %s (%s is a link on the server; not sent)", path, dir)}, true
		}
	}
	if tgt != nil {
		if tgt.Writable {
			return Warning{}, false
		}
		return Warning{Path: path, Kind: "not writable", Owner: tgt.Owner, Culprit: path,
			Text: fmt.Sprintf("not writable: %s (owner %s, you are %s)", path, tgt.Owner, user)}, true
	}
	dir := parentOf(path)
	for dir != "." {
		if d, ok := b.dirs[dir]; ok {
			if d.Writable {
				return Warning{}, false
			}
			return Warning{Path: path, Kind: "not writable", Owner: d.Owner, Culprit: dir,
				Text: fmt.Sprintf("not writable: %s (folder %s is owned by %s, you are %s)", path, dir, d.Owner, user)}, true
		}
		dir = parentOf(dir)
	}
	if b.remote.RootWritable {
		return Warning{}, false
	}
	return Warning{Path: path, Kind: "not writable", Owner: b.remote.RootOwner, Culprit: ".",
		Text: fmt.Sprintf("not writable: %s (the remote folder is owned by %s, you are %s)", path, b.remote.RootOwner, user)}, true
}

// windowsNames: download to a Windows client. Windows treats two names that differ only in case as one
// file, so a clash must not reach the disk: the remote name is not downloaded, and the local file of
// that name is kept even under --delete (it is the file the remote name would have replaced).
func (b *builder) windowsNames(remote []scan.Entry) {
	warned := map[string]bool{}
	warn := func(low string, w Warning) {
		if !warned[low] {
			warned[low] = true
			b.p.Warn = append(b.p.Warn, w)
		}
	}

	remoteName := map[string]string{}
	for _, e := range remote {
		low := strings.ToLower(e.Path)
		if _, ok := remoteName[low]; !ok {
			remoteName[low] = e.Path
		}
	}
	var deletes []Item
	for _, it := range b.p.Delete {
		low := strings.ToLower(it.Path)
		if name, ok := remoteName[low]; ok {
			warn(low, clash(name, name, it.Path))
			continue
		}
		deletes = append(deletes, it)
	}
	b.p.Delete = deletes

	localLower := map[string]string{}
	for _, e := range b.local {
		if e.Type == 'f' || e.Type == 'l' {
			localLower[strings.ToLower(e.Path)] = e.Path
		}
	}
	seen := map[string]string{}
	var kept []Item
	for _, it := range b.p.Send {
		if tarx.InvalidWindowsName(it.Path) != nil {
			b.p.Warn = append(b.p.Warn, Warning{Path: it.Path, Kind: "invalid name",
				Text: fmt.Sprintf("invalid name: %s (Windows cannot hold this name)", it.Path)})
			continue
		}
		low := strings.ToLower(it.Path)
		if prev, ok := seen[low]; ok {
			warn(low, clash(it.Path, prev, it.Path))
			continue
		}
		if ln, ok := localLower[low]; ok && ln != it.Path {
			warn(low, clash(it.Path, it.Path, ln))
			continue
		}
		seen[low] = it.Path
		kept = append(kept, it)
	}
	b.p.Send = kept
}

func clash(path, a, c string) Warning {
	return Warning{Path: path, Kind: "case clash",
		Text: fmt.Sprintf("case clash: %s and %s (Windows treats them as one file)", a, c)}
}

// folders fills Dirs (folders to create on the target) and RmDirs (folders to try to remove after deletes).
func (b *builder) folders(src, tgt []scan.Entry) {
	need := map[string]bool{}
	for _, it := range b.p.Send {
		addAncestors(need, it.Path)
	}
	srcHasChild := map[string]bool{}
	for _, e := range src {
		addAncestors(srcHasChild, e.Path)
	}
	srcDirs := map[string]bool{}
	for _, e := range src {
		if e.Type == 'd' {
			srcDirs[e.Path] = true
			if !srcHasChild[e.Path] {
				need[e.Path] = true
			}
		}
	}
	tgtDirs := map[string]bool{}
	for _, e := range tgt {
		if e.Type == 'd' {
			tgtDirs[e.Path] = true
		}
	}
	for d := range need {
		if !tgtDirs[d] {
			b.p.Dirs = append(b.p.Dirs, d)
		}
	}
	sortByDepth(b.p.Dirs, false)

	if !b.o.Delete {
		return
	}
	cand := map[string]bool{}
	for _, it := range b.p.Delete {
		addAncestors(cand, it.Path)
	}
	for d := range tgtDirs {
		cand[d] = true
	}
	for d := range cand {
		if !srcDirs[d] {
			b.p.RmDirs = append(b.p.RmDirs, d)
		}
	}
	sortByDepth(b.p.RmDirs, true)
}

func addAncestors(set map[string]bool, p string) {
	for d := parentOf(p); d != "."; d = parentOf(d) {
		set[d] = true
	}
}

func parentOf(p string) string {
	i := strings.LastIndexByte(p, '/')
	if i < 0 {
		return "."
	}
	return p[:i]
}

// sortByDepth sorts parents first, or deepest first when deepest is set; equal depths sort by path.
func sortByDepth(paths []string, deepest bool) {
	sort.Slice(paths, func(i, j int) bool {
		di, dj := strings.Count(paths[i], "/"), strings.Count(paths[j], "/")
		if di != dj {
			if deepest {
				return di > dj
			}
			return di < dj
		}
		return paths[i] < paths[j]
	})
}

func sortItems(items []Item) {
	sort.Slice(items, func(i, j int) bool { return items[i].Path < items[j].Path })
}

func filterScope(entries []scan.Entry, scopes []string) []scan.Entry {
	var out []scan.Entry
	for _, e := range entries {
		if InScope(e.Path, scopes) {
			out = append(out, e)
		}
	}
	return out
}

func countType(entries []scan.Entry, t byte) int {
	n := 0
	for _, e := range entries {
		if e.Type == t {
			n++
		}
	}
	return n
}
