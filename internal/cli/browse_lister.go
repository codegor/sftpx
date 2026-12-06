package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"

	"sftpx/internal/browse"
	"sftpx/internal/ignore"
	"sftpx/internal/scan"
	"sftpx/internal/transport"
)

// dirLister lists one folder of the remote tree with one DirScript run. run is a single ssh call (--json, --plain)
// or a request on the long-lived connection (the picker).
type dirLister struct {
	run      func(ctx context.Context, script string, stdout io.Writer) error
	rootPath string
	describe string
	cap      int
	matcher  *ignore.Matcher
	// cwdPath turns a project-relative path into the one `down` takes from the current folder; nil keeps it.
	cwdPath func(string) string
}

func (l *dirLister) List(ctx context.Context, dir string) (browse.Dir, error) {
	script, err := transport.DirScript(l.rootPath, dir, l.cap)
	if err != nil {
		return browse.Dir{}, &browse.DirErr{Kind: "failed", Text: err.Error()}
	}
	var out bytes.Buffer
	if err := l.run(ctx, script, &out); err != nil {
		return browse.Dir{}, err
	}
	listing, err := scan.ParseDir(out.Bytes(), dir)
	if err != nil {
		return browse.Dir{}, l.refusal(err, out.Bytes(), dir)
	}
	return l.convert(listing), nil
}

// refusal turns the listing errors into the words of part 5, section 9.
func (l *dirLister) refusal(err error, raw []byte, dir string) error {
	de, ok := err.(*scan.DirError)
	if !ok {
		return &browse.DirErr{Kind: "failed", Text: err.Error()}
	}
	switch de.Kind {
	case "missing-root":
		return &browse.DirErr{Kind: de.Kind, Text: "remote folder does not exist: " + l.describe + missingRootHint}
	case "not-folder":
		return &browse.DirErr{Kind: de.Kind, Text: fmt.Sprintf("not a folder on the server: %s (%s)", dir, l.describe)}
	case "is-file":
		get := dir
		if l.cwdPath != nil {
			get = l.cwdPath(dir)
		}
		return &browse.DirErr{Kind: de.Kind, Text: fmt.Sprintf("not a folder on the server: %s (%s). To get a file: sftpx down %s", dir, l.describe, hintPath(get))}
	case "denied":
		return &browse.DirErr{Kind: de.Kind, Text: fmt.Sprintf("cannot read %s (owner %s, you are %s)", dir, de.Detail, userIn(raw))}
	case "link", "outside":
		return &browse.DirErr{Kind: de.Kind, Text: fmt.Sprintf("refused: %s leads outside %s or through a link", dir, l.describe)}
	}
	return &browse.DirErr{Kind: "failed", Text: err.Error()}
}

func userIn(raw []byte) string {
	for _, rec := range bytes.Split(raw, []byte{0}) {
		if name, ok := strings.CutPrefix(string(rec), "USER\t"); ok {
			return name
		}
	}
	return "?"
}

func (l *dirLister) convert(listing scan.DirListing) browse.Dir {
	d := browse.Dir{Owner: listing.DirOwner, Writable: listing.DirWritable, Truncated: listing.Truncated, User: listing.User}
	for _, e := range listing.Entries {
		name := e.Path[strings.LastIndexByte(e.Path, '/')+1:]
		d.Entries = append(d.Entries, browse.Entry{
			Name:     name,
			Kind:     e.Type,
			Size:     e.Size,
			Mtime:    e.Mtime,
			Owner:    e.Owner,
			Writable: e.Writable,
			Ignored:  l.matcher.Match(e.Path, e.Type == 'd'),
		})
	}
	return d
}

const missingRootHint = `; "sftpx up" creates it and sends the local files (if the path is wrong, fix "remotePath" in the config)`
