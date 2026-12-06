package cli

import (
	"encoding/json"
	"io"

	"sftpx/internal/compare"
	"sftpx/internal/scan"
	"sftpx/internal/transport"
)

type jsonLocal struct {
	Size  int64   `json:"size"`
	Mtime float64 `json:"mtime"`
}

type jsonRemote struct {
	Size     int64   `json:"size"`
	Mtime    float64 `json:"mtime"`
	Owner    string  `json:"owner"`
	Writable bool    `json:"writable"`
}

type jsonFile struct {
	Path   string      `json:"path"`
	Status string      `json:"status"`
	Local  *jsonLocal  `json:"local"`
	Remote *jsonRemote `json:"remote"`
}

type jsonReport struct {
	Project    string         `json:"project"`
	Remote     string         `json:"remote"`
	RemoteUser string         `json:"remoteUser"`
	Files      []jsonFile     `json:"files"`
	Summary    map[string]int `json:"summary"`
}

type jsonTreeEntry struct {
	Path     string  `json:"path"`
	Type     string  `json:"type"`
	Size     int64   `json:"size"`
	Mtime    float64 `json:"mtime"`
	Owner    string  `json:"owner"`
	Writable bool    `json:"writable"`
}

type jsonTree struct {
	Remote     string          `json:"remote"`
	RemoteUser string          `json:"remoteUser"`
	Entries    []jsonTreeEntry `json:"entries"`
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// files are the rows to list; summary counts all rows.
func (p *project) report(rem transport.Remote, listing scan.Listing, files, all []compare.Row) jsonReport {
	rep := jsonReport{Project: p.cfg.Name, Remote: rem.Describe(), RemoteUser: listing.User, Files: []jsonFile{}, Summary: statusCounts(all)}
	for _, r := range files {
		f := jsonFile{Path: r.Path, Status: r.Status}
		if r.Local != nil {
			f.Local = &jsonLocal{Size: r.Local.Size, Mtime: r.Local.Mtime}
		}
		if r.Remote != nil {
			f.Remote = &jsonRemote{Size: r.Remote.Size, Mtime: r.Remote.Mtime, Owner: r.Remote.Owner, Writable: r.Remote.Writable}
		}
		rep.Files = append(rep.Files, f)
	}
	return rep
}

func treeReport(rem transport.Remote, listing scan.Listing, entries []scan.Entry) jsonTree {
	rep := jsonTree{Remote: rem.Describe(), RemoteUser: listing.User, Entries: []jsonTreeEntry{}}
	for _, en := range entries {
		rep.Entries = append(rep.Entries, jsonTreeEntry{Path: en.Path, Type: typeName(en.Type), Size: en.Size, Mtime: en.Mtime, Owner: en.Owner, Writable: en.Writable})
	}
	return rep
}

func typeName(t byte) string {
	switch t {
	case 'd':
		return "folder"
	case 'l':
		return "symlink"
	}
	return "file"
}
