package cli

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"sftpx/internal/browse"
	"sftpx/internal/term"
	"sftpx/internal/transport"
	"sftpx/internal/xfer"
)

const browseHelp = `usage: sftpx browse [path] [--json] [--plain] [-y]
pick server folders and files on screen; --json or --plain list one folder level
example: sftpx browse app/config --json
-y: when the remote folder does not exist, create it without asking
keys:
  Up/Down j/k   move           PgUp/PgDn g/G   page, first, last
  Enter/Right   open a folder  Left/h/Backspace  back (never above the remote folder)
  d             download the highlighted entry  D   download the folder on screen
  type or /     filter this folder               Esc  clear the filter   r   reload
  q or Ctrl+C   quit
Esc while a folder loads cancels it and costs one new connection.
`

const browseNeedsTerminal = `  for programs: sftpx browse [path] --json    one folder level as JSON
                sftpx browse [path] --plain   one folder level as text
                sftpx down <path> -y          download a file or folder
`

func (e *env) cmdBrowse(args []string) (int, error) {
	if hasHelp(args) {
		fmt.Fprint(e.stdout, browseHelp)
		return 0, nil
	}
	fs := newFlags("browse")
	asJSON := fs.Bool("json", false, "")
	asPlain := fs.Bool("plain", false, "")
	yes := fs.Bool("y", false, "")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return e.argErr("browse", fs, args, err)
	}
	if *asJSON && *asPlain {
		return 2, errors.New("use --json or --plain, not both")
	}
	if len(pos) > 1 {
		return 2, errors.New("browse takes one folder (see: sftpx browse --help)")
	}
	hook := browseHook()
	listOnly := *asJSON || *asPlain
	if !listOnly && hook == nil && !(isTerminal(e.stdin) && isTerminal(e.stdout)) {
		e.browseNoTerminal()
		return 2, errors.New("browse needs a terminal (stdin and stdout must both be a terminal)")
	}
	p, err := loadProject()
	if err != nil {
		return 2, err
	}
	scopes, err := p.scopes(pos)
	if err != nil {
		return 2, err
	}
	start := "."
	if len(scopes) == 1 {
		start = scopes[0]
	}
	rem, err := p.connect()
	if err != nil {
		return 1, err
	}
	if listOnly {
		return e.browseOnce(p, rem, start, *asJSON, *yes)
	}
	return e.browsePicker(p, rem, start, hook, *yes)
}

func dirCap() int {
	var n int
	if _, err := fmt.Sscan(os.Getenv("SFTPX_TEST_BROWSE_MAX"), &n); err == nil && n > 0 {
		return n
	}
	return transport.MaxDirEntries
}

// browseOnce lists one folder level with one ssh call and prints it.
func (e *env) browseOnce(p *project, rem transport.Remote, start string, asJSON, yes bool) (int, error) {
	l := &dirLister{
		run: func(ctx context.Context, script string, out io.Writer) error {
			return rem.Run(ctx, script, nil, out, nil)
		},
		rootPath: rem.Path(),
		describe: rem.Describe(),
		cap:      dirCap(),
		matcher:  p.matcher,
		cwdPath:  p.cwdPath,
	}
	ctx := context.Background()
	d, err := l.List(ctx, start)
	created := false
	if isMissingRoot(err) {
		if err := e.makeMissingRoot(ctx, rem, p.cfg.RelFile(), bufio.NewReader(e.stdin), yes, interactive(e.stdin), asJSON); err != nil {
			return 1, err
		}
		created = true
		d, err = l.List(ctx, start)
	}
	if err != nil {
		return 1, err
	}
	if asJSON {
		doc := browseJSON(rem.Describe(), start, d)
		doc.Created = created
		return 0, writeJSON(e.stdout, doc)
	}
	e.writeBrowsePlain(rem, start, d, p.cwdPath)
	return 0, nil
}

type browseJSONEntry struct {
	Name     string  `json:"name"`
	Path     string  `json:"path"`
	Type     string  `json:"type"`
	Size     *int64  `json:"size"`
	Mtime    float64 `json:"mtime"`
	Owner    string  `json:"owner"`
	Writable bool    `json:"writable"`
	Ignored  bool    `json:"ignored"`
}

type browseJSONFolder struct {
	Owner    string `json:"owner"`
	Writable bool   `json:"writable"`
}

type browseJSONDoc struct {
	Remote     string            `json:"remote"`
	RemoteUser string            `json:"remoteUser"`
	Path       string            `json:"path"`
	Folder     browseJSONFolder  `json:"folder"`
	Truncated  bool              `json:"truncated"`
	Entries    []browseJSONEntry `json:"entries"`
	Created    bool              `json:"created,omitempty"`
}

func childPath(dir, name string) string {
	if dir == "." {
		return name
	}
	return dir + "/" + name
}

func browseJSON(remote, dir string, d browse.Dir) browseJSONDoc {
	doc := browseJSONDoc{
		Remote:     remote,
		RemoteUser: d.User,
		Path:       dir,
		Folder:     browseJSONFolder{Owner: d.Owner, Writable: d.Writable},
		Truncated:  d.Truncated,
		Entries:    make([]browseJSONEntry, 0, len(d.Entries)),
	}
	for _, e := range d.Entries {
		je := browseJSONEntry{
			Name:     e.Name,
			Path:     childPath(dir, e.Name),
			Type:     typeName(e.Kind),
			Mtime:    e.Mtime,
			Owner:    e.Owner,
			Writable: e.Writable,
			Ignored:  e.Ignored,
		}
		if e.Kind == 'f' {
			size := e.Size
			je.Size = &size
		}
		doc.Entries = append(doc.Entries, je)
	}
	return doc
}

func (e *env) writeBrowsePlain(rem transport.Remote, dir string, d browse.Dir, cwdPath func(string) string) {
	where := rem.Describe()
	if dir != "." {
		where += "/" + dir
	}
	access := "writable"
	if !d.Writable {
		access = "read-only for you"
	}
	fmt.Fprintf(e.stdout, "%s  (owner %s, %s)\n", where, term.Sanitize(d.Owner), access)
	var rows [][]string
	folders, files, links := 0, 0, 0
	for _, en := range d.Entries {
		size := "-"
		switch en.Kind {
		case 'd':
			folders++
		case 'l':
			links++
		default:
			files++
			size = humanSize(en.Size)
		}
		name := term.Sanitize(en.Name)
		if en.Kind == 'd' {
			name += "/"
		}
		var marks []string
		if !en.Writable {
			marks = append(marks, "!ro")
		}
		if en.Ignored {
			marks = append(marks, "(ignored)")
		}
		if en.Kind == 'l' {
			marks = append(marks, "(symlink)")
		}
		if len(marks) > 0 {
			name += "  " + strings.Join(marks, " ")
		}
		rows = append(rows, []string{typeName(en.Kind), size, mtimeText(en.Mtime), term.Sanitize(en.Owner), name})
	}
	if len(rows) > 0 {
		renderTable(e.stdout, []string{"TYPE", "SIZE", "MODIFIED", "OWNER", "NAME"}, rows, false)
	}
	summary := fmt.Sprintf("%s: %s, %s", countOf(len(d.Entries), "entry", "entries"),
		countOf(folders, "folder", "folders"), countOf(files, "file", "files"))
	if links > 0 {
		summary += ", " + countOf(links, "link", "links")
	}
	fmt.Fprintln(e.stdout, summary)
	if d.Truncated {
		fmt.Fprintf(e.stdout, "showing the first %d entries; the folder has more\n", len(d.Entries))
	}
	download := "sftpx down -y"
	if dir != "." {
		download = "sftpx down " + hintPath(cwdPath(dir)) + " -y"
	}
	fmt.Fprintf(e.stdout, "download: %s   (one level only: sftpx browse <folder> --plain goes deeper)\n", download)
}

// browsePicker shows the picker and, after a choice, runs the download of part 2 with a question.
func (e *env) browsePicker(p *project, rem transport.Remote, start string, hook *browseTest, yes bool) (int, error) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	conn := transport.NewConn(rem, transport.ConnEvents{})
	defer conn.Close()

	if tty := interactive(e.stdin); yes || tty {
		missing, err := remoteRootMissing(ctx, rem)
		if err != nil {
			return 1, err
		}
		if missing {
			if err := e.makeMissingRoot(ctx, rem, p.cfg.RelFile(), bufio.NewReader(e.stdin), yes, tty, false); err != nil {
				return 1, err
			}
		}
	}

	var keys term.KeyReader
	var screen term.Screen
	var closeTerm func()
	var hint string
	var ascii bool
	if hook != nil {
		keys = &scriptedKeys{keys: hook.keys()}
		screen = &term.PlainScreen{W: e.stdout, Cols: hook.cols, Rows: hook.rows}
	} else {
		in, okIn := e.stdin.(*os.File)
		out, okOut := e.stdout.(*os.File)
		var sess *term.Session
		err := term.ErrNotTerminal
		if okIn && okOut {
			sess, err = term.Open(in, out, transport.GitTool("stty.exe"))
		}
		if err != nil {
			e.browseNoTerminal()
			return 2, openErr(err)
		}
		keys, screen, closeTerm = sess.Keys, sess.Screen, sess.Close
		hint, ascii = sess.Hint, sess.ASCII
	}
	defer func() {
		if closeTerm != nil {
			closeTerm()
		}
	}()

	lister := &dirLister{
		run: func(c context.Context, script string, out io.Writer) error {
			return conn.Run(c, script, nil, out, nil)
		},
		rootPath: rem.Path(),
		describe: rem.Describe(),
		cap:      dirCap(),
		matcher:  p.matcher,
		cwdPath:  p.cwdPath,
	}
	res, err := browse.Run(ctx, browse.Deps{
		Keys:       keys,
		Screen:     screen,
		Lister:     lister,
		Remote:     rem.Describe(),
		Start:      start,
		ConfigFile: p.cfg.RelFile(),
		Now:        time.Now,
		Sync:       hook != nil,
		Hint:       hint,
		ASCII:      ascii,
	})
	if closeTerm != nil {
		closeTerm()
		closeTerm = nil
	}
	conn.Close()
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return 1, errors.New("stopped by a signal; nothing was downloaded")
		}
		return 1, err
	}
	if res.Choice == nil {
		return 0, nil
	}
	where := res.Choice.Path
	if where == "." {
		where = ""
	}
	target := filepath.Join(p.root, filepath.FromSlash(res.Choice.Path))
	picked, opts := pickedDownload(e, res.Leftover, where)
	dctx, dstop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer dstop()
	return picked.runSync(dctx, xfer.Down, opts, []string{target})
}

// pickedDownload is the env and options of the download after a choice. The leftover keys are the first input of
// the question; whether stdin is a terminal is asked of the original stdin, as a wrapped reader is never one.
func pickedDownload(e *env, leftover []byte, where string) (*env, syncOpts) {
	picked := *e
	picked.stdin = io.MultiReader(bytes.NewReader(leftover), e.stdin)
	return &picked, syncOpts{confirm: true, where: where, tty: interactive(e.stdin)}
}

func (e *env) browseNoTerminal() {
	fmt.Fprint(e.stderr, browseNeedsTerminal)
}

// browseReady tells whether the terminal can show the picker. A bare "sftpx" falls back to the status when it cannot
// (Git Bash without stty, TERM=dumb), so it does not connect first and then fail.
func browseReady(e *env) bool {
	if browseHook() != nil {
		return true
	}
	in, okIn := e.stdin.(*os.File)
	out, okOut := e.stdout.(*os.File)
	if !okIn || !okOut {
		return false
	}
	sess, err := term.Open(in, out, transport.GitTool("stty.exe"))
	if err != nil {
		return false
	}
	sess.Close()
	return true
}

// openErr names a stream that is not a terminal; the other reasons come from the terminal code as they are.
func openErr(err error) error {
	if errors.Is(err, term.ErrNotTerminal) {
		return errors.New("stdin and stdout must both be a terminal")
	}
	return err
}

// hintPath quotes a project-relative path for a command the user copies; a plain path stays as it is.
func hintPath(p string) string {
	plain := p != "" && strings.IndexFunc(p, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._/-+@=:,", r))
	}) < 0
	if plain {
		return p
	}
	return "'" + strings.ReplaceAll(p, "'", `'\''`) + "'"
}

func wantBrowse(cfgFound, stdinTTY, stdoutTTY, hook bool) bool {
	return cfgFound && ((stdinTTY && stdoutTTY) || hook)
}
