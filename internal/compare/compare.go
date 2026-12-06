package compare

import (
	"sort"

	"sftpx/internal/scan"
)

const (
	OnlyLocal   = "only local"
	OnlyRemote  = "only remote"
	Same        = "same"
	SizeDiffers = "size differs"
	LocalNewer  = "local newer"
	RemoteNewer = "remote newer"
	Skipped     = "skipped (symlink)"
)

var Statuses = []string{Same, OnlyLocal, OnlyRemote, LocalNewer, RemoteNewer, SizeDiffers, Skipped}

type Row struct {
	Path   string
	Status string
	Local  *scan.Entry
	Remote *scan.Entry
}

func Compare(local, remote []scan.Entry, tolSec float64) []Row {
	lm := index(local)
	rm := index(remote)
	seen := map[string]bool{}
	var paths []string
	for p := range lm {
		seen[p] = true
		paths = append(paths, p)
	}
	for p := range rm {
		if !seen[p] {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)
	rows := make([]Row, 0, len(paths))
	for _, p := range paths {
		l, r := lm[p], rm[p]
		row := Row{Path: p, Local: l, Remote: r}
		switch {
		case (l != nil && l.Type == 'l') || (r != nil && r.Type == 'l'):
			row.Status = Skipped
		case l != nil && r == nil:
			row.Status = OnlyLocal
		case l == nil && r != nil:
			row.Status = OnlyRemote
		default:
			diff := l.Mtime - r.Mtime
			switch {
			case diff > tolSec:
				row.Status = LocalNewer
			case diff < -tolSec:
				row.Status = RemoteNewer
			case l.Size != r.Size:
				row.Status = SizeDiffers
			default:
				row.Status = Same
			}
		}
		rows = append(rows, row)
	}
	return rows
}

func index(entries []scan.Entry) map[string]*scan.Entry {
	m := make(map[string]*scan.Entry)
	for i := range entries {
		if t := entries[i].Type; t == 'f' || t == 'l' {
			m[entries[i].Path] = &entries[i]
		}
	}
	return m
}
