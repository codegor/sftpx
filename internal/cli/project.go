package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"sftpx/internal/compare"
	"sftpx/internal/config"
	"sftpx/internal/ignore"
	"sftpx/internal/scan"
	"sftpx/internal/transport"
)

type project struct {
	cfg     *config.Config
	root    string
	file    string
	matcher *ignore.Matcher
}

func loadProject() (*project, error) {
	cfg, root, file, err := config.Load(workDir())
	if err != nil {
		return nil, err
	}
	return &project{cfg: cfg, root: root, file: file, matcher: ignore.New(cfg.Ignore)}, nil
}

func (p *project) connect() (transport.Remote, error) {
	return transport.New(p.cfg)
}

func (p *project) scopes(args []string) ([]string, error) {
	var out []string
	for _, a := range args {
		abs := a
		if !filepath.IsAbs(a) {
			abs = filepath.Join(workDir(), a)
		}
		rel, err := filepath.Rel(p.root, abs)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return nil, fmt.Errorf("path is outside the project: %s", a)
		}
		rel = filepath.ToSlash(rel)
		out = append(out, rel)
	}
	return out, nil
}

// cwdPath is a project-relative path as the commands take it: relative to the current folder.
func (p *project) cwdPath(path string) string {
	rel, err := filepath.Rel(workDir(), filepath.Join(p.root, filepath.FromSlash(path)))
	if err != nil {
		return path
	}
	return filepath.ToSlash(rel)
}

func inScope(path string, scopes []string) bool {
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

func filterRows(rows []compare.Row, scopes []string) []compare.Row {
	out := []compare.Row{}
	for _, r := range rows {
		if inScope(r.Path, scopes) {
			out = append(out, r)
		}
	}
	return out
}

func (p *project) reportNoMatch(w io.Writer, args, scopes []string, rows []compare.Row) int {
	code := 0
	for i, s := range scopes {
		if s == "." || slices.ContainsFunc(rows, func(r compare.Row) bool { return inScope(r.Path, []string{s}) }) {
			continue
		}
		fmt.Fprintf(w, "note: no file matches: %s (check the spelling, or the \"ignore\" list in %s)\n", args[i], p.cfg.RelFile())
		code = 2
	}
	return code
}

func countCompared(rows []compare.Row) int {
	n := 0
	for _, r := range rows {
		if r.Status != compare.Skipped {
			n++
		}
	}
	return n
}

func differing(rows []compare.Row) []compare.Row {
	out := []compare.Row{}
	for _, r := range rows {
		if r.Status != compare.Same && r.Status != compare.Skipped {
			out = append(out, r)
		}
	}
	return out
}

func (p *project) fetchRemote(rem transport.Remote) (scan.Listing, error) {
	var out bytes.Buffer
	if err := rem.Run(context.Background(), transport.ListScript(rem.Path()), nil, &out, io.Discard); err != nil {
		return scan.Listing{}, err
	}
	return scan.ParseRemote(out.Bytes(), p.matcher)
}

func (p *project) compareAll(rem transport.Remote) (scan.Listing, []compare.Row, error) {
	local, err := scan.Local(p.root, p.matcher)
	if err != nil {
		return scan.Listing{}, nil, err
	}
	listing, err := p.fetchRemote(rem)
	if err != nil {
		return scan.Listing{}, nil, err
	}
	return listing, compare.Compare(local, listing.Entries, p.cfg.MtimeToleranceSec), nil
}

func noteMissing(w io.Writer, listing scan.Listing, rem transport.Remote) {
	if listing.Missing {
		fmt.Fprintf(w, "note: remote folder does not exist yet: %s\n", rem.Describe())
	}
}
