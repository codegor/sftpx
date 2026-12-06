package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"sftpx/internal/compare"
	"sftpx/internal/config"
	"sftpx/internal/registry"
	"sftpx/internal/scan"
	"sftpx/internal/transport"
)

func (e *env) cmdLs(args []string) (int, error) {
	fs := newFlags("ls")
	remote := fs.Bool("remote", false, "")
	asJSON := fs.Bool("json", false, "")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return e.argErr("ls", fs, args, err)
	}
	p, err := loadProject()
	if err != nil {
		return 2, err
	}
	scopes, err := p.scopes(pos)
	if err != nil {
		return 2, err
	}
	rem, err := p.connect()
	if err != nil {
		return 1, err
	}
	if *remote {
		return e.lsRemote(p, rem, pos, scopes, *asJSON)
	}
	listing, all, err := p.compareAll(rem)
	if err != nil {
		return 1, err
	}
	rows := filterRows(all, scopes)
	noteMissing(e.stderr, listing, rem)
	code := p.reportNoMatch(e.stderr, pos, scopes, all)
	if *asJSON {
		if err := writeJSON(e.stdout, p.report(rem, listing, rows, rows)); err != nil {
			return 1, err
		}
		return code, nil
	}
	if code != 0 && len(rows) == 0 {
		return code, nil
	}
	renderRows(e.stdout, rows)
	fmt.Fprintln(e.stdout, summaryLine(rows))
	return code, nil
}

func (e *env) cmdDiff(args []string) (int, error) {
	fs := newFlags("diff")
	asJSON := fs.Bool("json", false, "")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return e.argErr("diff", fs, args, err)
	}
	p, err := loadProject()
	if err != nil {
		return 2, err
	}
	scopes, err := p.scopes(pos)
	if err != nil {
		return 2, err
	}
	rem, err := p.connect()
	if err != nil {
		return 2, err
	}
	listing, all, err := p.compareAll(rem)
	if err != nil {
		return 2, err
	}
	rows := filterRows(all, scopes)
	diffs := differing(rows)
	noteMissing(e.stderr, listing, rem)
	code := p.reportNoMatch(e.stderr, pos, scopes, all)
	if code == 0 && len(diffs) > 0 {
		code = 1
	}
	if *asJSON {
		if err := writeJSON(e.stdout, p.report(rem, listing, diffs, rows)); err != nil {
			return 2, err
		}
		return code, nil
	}
	if len(diffs) == 0 {
		if code == 0 {
			if compared := countCompared(rows); compared == 0 {
				fmt.Fprintln(e.stdout, "no files to compare")
			} else {
				fmt.Fprintf(e.stdout, "all %d files are the same\n", compared)
			}
		}
		return code, nil
	}
	renderRows(e.stdout, diffs)
	fmt.Fprintln(e.stdout, summaryLine(rows))
	return code, nil
}

func (e *env) lsRemote(p *project, rem transport.Remote, args, scopes []string, asJSON bool) (int, error) {
	listing, err := p.fetchRemote(rem)
	if err != nil {
		return 1, err
	}
	var entries []scan.Entry
	for _, en := range listing.Entries {
		if inScope(en.Path, scopes) {
			entries = append(entries, en)
		}
	}
	sort.SliceStable(entries, func(i, j int) bool { return treeLess(entries[i], entries[j]) })
	noteMissing(e.stderr, listing, rem)
	found := make([]compare.Row, len(listing.Entries))
	for i, en := range listing.Entries {
		found[i].Path = en.Path
	}
	code := p.reportNoMatch(e.stderr, args, scopes, found)
	if asJSON {
		if err := writeJSON(e.stdout, treeReport(rem, listing, entries)); err != nil {
			return 1, err
		}
		return code, nil
	}
	if code != 0 && len(entries) == 0 {
		return code, nil
	}
	var rows [][]string
	for _, en := range entries {
		label := strings.Repeat("  ", strings.Count(en.Path, "/")) + en.Path[strings.LastIndex(en.Path, "/")+1:]
		size := "-"
		if en.Type == 'd' {
			label += "/"
		} else {
			size = humanSize(en.Size)
		}
		if !en.Writable {
			label += " !ro"
		}
		rows = append(rows, []string{label, size, mtimeText(en.Mtime), en.Owner})
	}
	renderTable(e.stdout, []string{"NAME", "SIZE", "MODIFIED", "OWNER"}, rows, false)
	fmt.Fprintln(e.stdout, countOf(len(entries), "entry", "entries"))
	return code, nil
}

func treeLess(a, b scan.Entry) bool {
	pa := strings.Split(a.Path, "/")
	pb := strings.Split(b.Path, "/")
	for i := 0; i < len(pa) && i < len(pb); i++ {
		if pa[i] == pb[i] {
			continue
		}
		da := len(pa)-1 > i || a.Type == 'd'
		db := len(pb)-1 > i || b.Type == 'd'
		if da != db {
			return da
		}
		return pa[i] < pb[i]
	}
	return len(pa) < len(pb)
}

func (e *env) cmdStatus(args []string) (int, error) {
	fs := newFlags("status")
	asJSON := fs.Bool("json", false, "")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return e.argErr("status", fs, args, err)
	}
	if len(pos) > 0 {
		return 2, errors.New("status takes no path (see: sftpx status --help)")
	}
	p, err := loadProject()
	if err != nil {
		return 2, err
	}
	rep := p.statusReport()
	if *asJSON {
		if err := writeJSON(e.stdout, rep); err != nil {
			return 1, err
		}
		return 0, nil
	}
	printStatus(e.stdout, rep)
	return 0, nil
}

type statusReport struct {
	Project    string       `json:"project"`
	Root       string       `json:"root"`
	Config     string       `json:"config"`
	Remote     string       `json:"remote"`
	SSH        string       `json:"ssh"`
	SSHError   string       `json:"sshError,omitempty"`
	Ignore     []string     `json:"ignore"`
	Watch      config.Watch `json:"watch"`
	WatchState string       `json:"watchState"`
	WatchNote  string       `json:"watchNote"`
	WatchInfo  *watchInfo   `json:"watchInfo"`
	watchLines []string
	Conflicts  []string `json:"conflicts"`
	Log        []string `json:"log"`
}

// statusReport reads local files only; it never connects to the server.
func (p *project) statusReport() statusReport {
	var rep statusReport
	rep.Project = p.cfg.Name
	rep.Root = p.root
	rep.Config = p.file
	rep.Remote = transport.DescribeRemote(p.cfg.Host, p.cfg.RemotePath)
	rep.SSH = "fake remote"
	if !transport.IsFake() {
		sshPath, err := transport.FindSSH(p.cfg)
		rep.SSH = sshPath
		if err != nil {
			rep.SSHError = err.Error()
		}
	}
	rep.Ignore = append([]string{}, p.cfg.Ignore...)
	rep.Watch = p.cfg.Watch
	now := time.Now()
	view := watchStatus(p.root, now)
	if view.Info != nil {
		view.Lines = append(view.Lines, eventsLine(view.ws, now, p.cfg.Watch.ProbeMin))
	}
	rep.WatchState, rep.WatchNote, rep.WatchInfo, rep.watchLines = view.State, view.Note, view.Info, view.Lines
	rep.Conflicts = readLines(filepath.Join(p.root, ".sftpx", "conflicts"))
	logLines := readLines(filepath.Join(p.root, ".sftpx", "log"))
	if len(logLines) > 5 {
		logLines = logLines[len(logLines)-5:]
	}
	rep.Log = logLines
	return rep
}

func printStatus(w io.Writer, r statusReport) {
	row := func(label, value string) {
		fmt.Fprintf(w, "%-10s %s\n", label, value)
	}
	row("project", r.Project)
	row("root", r.Root)
	row("config", r.Config)
	row("remote", r.Remote)
	ssh := r.SSH
	if r.SSHError != "" {
		ssh = "not found: " + r.SSHError
	}
	row("ssh", ssh)
	ignoreText := "none"
	if len(r.Ignore) > 0 {
		ignoreText = strings.Join(r.Ignore, ", ")
	}
	row("ignore", ignoreText)
	w2 := r.Watch
	row("watch", fmt.Sprintf("mode %s, fallback %s, create %s, update %s, delete %s, deleteMax %d",
		w2.Mode, w2.Fallback, onOff(w2.Create), onOff(w2.Update), onOff(w2.Delete), w2.DeleteMax))
	row("state", r.WatchState+" "+r.WatchNote)
	for _, l := range r.watchLines {
		fmt.Fprintf(w, "%s\n", l)
	}
	if len(r.Conflicts) == 0 {
		row("conflicts", "none")
	} else {
		row("conflicts", fmt.Sprintf("%d open", len(r.Conflicts)))
		for _, c := range r.Conflicts {
			fmt.Fprintf(w, "  %s\n", c)
		}
	}
	if len(r.Log) == 0 {
		row("log", "none yet")
		return
	}
	row("log", "last lines:")
	for _, l := range r.Log {
		fmt.Fprintf(w, "  %s\n", l)
	}
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func readLines(path string) []string {
	out := []string{}
	data, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	for _, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		if strings.TrimSpace(line) != "" {
			out = append(out, line)
		}
	}
	return out
}

func (e *env) cmdInit(args []string) (int, error) {
	fs := newFlags("init")
	host := fs.String("host", "", "")
	remotePath := fs.String("remote-path", "", "")
	claude := fs.Bool("claude", false, "")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return e.argErr("init", fs, args, err)
	}
	if len(pos) > 0 {
		return 2, errors.New("init takes no path (see: sftpx init --help)")
	}
	root := workDir()
	written := false
	if _, statErr := os.Stat(filepath.Join(root, ".sftpx", "config.json")); statErr == nil {
		fmt.Fprintln(e.stdout, "exists, not changed: .sftpx/config.json")
		if err := config.EnsureGitignore(root); err != nil {
			return 2, err
		}
	} else {
		if err := e.writeConfig(root, *host, *remotePath); err != nil {
			return 2, err
		}
		fmt.Fprintln(e.stdout, "wrote .sftpx/config.json")
		fmt.Fprintln(e.stdout, "wrote .sftpx/.gitignore")
		written = true
	}
	name := filepath.Base(root)
	if cfg, _, _, err := config.Load(root); err == nil {
		name = cfg.Name
	}
	if err := registry.Add(name, root); err != nil {
		return 1, err
	}
	if written {
		listFile, err := registry.Path()
		if err != nil {
			return 1, err
		}
		fmt.Fprintf(e.stdout, "listed as %q in %s\n", name, listFile)
	}
	if *claude {
		status, err := writeSkill(root, Version)
		if err != nil {
			return 1, fmt.Errorf("cannot write %s: %v", skillRel, err)
		}
		switch status {
		case skillWritten:
			fmt.Fprintf(e.stdout, "wrote %s\n", skillRel)
		case skillSame:
			fmt.Fprintf(e.stdout, "exists, not changed: %s\n", skillRel)
		default:
			fmt.Fprintf(e.stdout, "exists, not changed: %s (delete it and run \"sftpx init --claude\" again to get the text of this version)\n", skillRel)
		}
	}
	if written {
		fmt.Fprintln(e.stdout, "next: sftpx diff")
	}
	return 0, nil
}

func (e *env) writeConfig(root, host, remotePath string) error {
	opts := config.InitOptions{}
	vs, err := config.ReadVSCode(root)
	if err != nil {
		return err
	}
	if vs != nil {
		opts = config.InitOptions{
			Host:         vs.Host,
			RemotePath:   vs.RemotePath,
			User:         vs.User,
			Port:         vs.Port,
			IdentityFile: vs.IdentityFile,
			Ignore:       vs.Ignore,
		}
	}
	if host != "" {
		opts.Host = host
	}
	if remotePath != "" {
		opts.RemotePath = remotePath
	}
	if opts.Host == "" || opts.RemotePath == "" {
		if !isTerminal(e.stdin) {
			return errors.New("init needs --host and --remote-path (no terminal to ask)")
		}
		r := bufio.NewReader(e.stdin)
		if opts.Host == "" {
			opts.Host = ask(r, e.stderr, "host: ")
		}
		if opts.RemotePath == "" {
			opts.RemotePath = ask(r, e.stderr, "remotePath: ")
		}
	}
	return config.WriteInit(root, opts)
}

func ask(r *bufio.Reader, w io.Writer, label string) string {
	fmt.Fprint(w, label)
	line, _ := r.ReadString('\n')
	return strings.TrimSpace(line)
}
