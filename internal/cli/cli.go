package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"sftpx/internal/config"
)

var (
	Version   = "dev"
	BuildDate = "unknown"
)

type env struct {
	stdin  io.Reader
	stdout io.Writer
	stderr io.Writer
}

type cmdDoc struct {
	name    string
	part    int
	usage   string
	summary string
	example string
}

var docs = []cmdDoc{
	{"init", 1, "sftpx init [--host H] [--remote-path P] [--claude]", "write .sftpx/config.json for this folder", "sftpx init --host srv --remote-path /var/www/project"},
	{"ls", 1, "sftpx ls [--remote] [--json] [path...]", "list every file with its status", "sftpx ls app/ config/app.php"},
	{"diff", 1, "sftpx diff [--json] [path...]", "show only the files that differ", "sftpx diff --json"},
	{"status", 1, "sftpx status [--json]", "show this project's config and state", "sftpx status --json"},
	{"version", 1, "sftpx version", "show the version and the build date (also -v, --version)", "sftpx version"},
	{"up", 2, "sftpx up [-n] [-y] [-f] [--all] [--delete] [--json] [path...]", "upload new and changed files", "sftpx up -n app/"},
	{"down", 2, "sftpx down [-n] [-y] [-f] [--all] [--delete] [--json] [path...]", "download new and changed files", "sftpx down .env -y"},
	{"browse", 5, "sftpx browse [path] [--json] [--plain] [-y]", "pick server folders and files on screen; --json or --plain list one folder level", "sftpx browse app/config --json"},
	{"watch", 3, "sftpx watch", "auto-sync local changes to the server in the foreground; Ctrl+C stops it", "sftpx watch"},
	{"start", 4, "sftpx start [name]", "start auto-sync in the background", "sftpx start"},
	{"stop", 4, "sftpx stop [name] | --all", "stop auto-sync", "sftpx stop --all"},
	{"log", 4, "sftpx log [name] [-n N] [--all] [-f | --no-follow]", "show the auto-sync log; -f follows it", "sftpx log -n 50 --no-follow"},
	{"ps", 4, "sftpx ps [--json] [--prune]", "all known projects in one table; --prune drops the ones whose folder is gone", "sftpx ps --json"},
	{"ui", 4, "sftpx ui [--no-open]", "live dashboard of all projects", "sftpx ui"},
	{"wait", 4, "sftpx wait [--timeout SEC] [--json]", "block until pending local changes are on the server", "sftpx wait && ssh srv 'run the tests'"},
	{"tray", 6, "sftpx tray [--install | --uninstall | --no-restart]", "an icon near the clock (Windows) or in the menu bar (macOS) that shows all projects; start and stop them from its menu", "sftpx tray"},
}

func Run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	e := &env{stdin: stdin, stdout: stdout, stderr: stderr}
	code, err := e.dispatch(args)
	if err != nil {
		fmt.Fprintf(stderr, "sftpx: %v\n", err)
	}
	return code
}

func (e *env) dispatch(args []string) (int, error) {
	if len(args) == 0 {
		_, _, _, cfgErr := config.Load(workDir())
		if wantBrowse(cfgErr == nil, isTerminal(e.stdin), isTerminal(e.stdout), browseHook() != nil) && browseReady(e) {
			return e.cmdBrowse(nil)
		}
		// A broken config must show its error through status, not hide behind the help.
		if cfgErr == nil || !errors.Is(cfgErr, config.ErrNoConfig) {
			return e.cmdStatus(nil)
		}
		e.help()
		return 0, nil
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "-h", "--help", "help":
		e.help()
		return 0, nil
	case "init":
		return e.cmdInit(rest)
	case "ls":
		return e.cmdLs(rest)
	case "diff":
		return e.cmdDiff(rest)
	case "status":
		return e.cmdStatus(rest)
	case "version", "-v", "-V", "--version":
		return e.cmdVersion(rest)
	case "up":
		return e.cmdUp(rest)
	case "down":
		return e.cmdDown(rest)
	case "watch":
		return e.cmdWatch(rest)
	case "start":
		return e.cmdStart(rest)
	case "stop":
		return e.cmdStop(rest)
	case "log":
		return e.cmdLog(rest)
	case "ps":
		return e.cmdPs(rest)
	case "wait":
		return e.cmdWait(rest)
	case "ui":
		return e.cmdUi(rest)
	case "tray":
		return e.cmdTray(rest)
	case "browse":
		return e.cmdBrowse(rest)
	}
	d, ok := lookupDoc(cmd)
	if !ok {
		if near := nearest(cmd); near != "" {
			return 2, fmt.Errorf("unknown command %q, did you mean %q? (see sftpx --help)", cmd, near)
		}
		return 2, fmt.Errorf("unknown command %q, see sftpx --help", cmd)
	}
	if hasHelp(rest) {
		e.usage(d)
		return 0, nil
	}
	fmt.Fprintf(e.stderr, "not built yet: %s comes in part %d\n", cmd, d.part)
	return 2, nil
}

func (e *env) help() {
	fmt.Fprintln(e.stdout, "sftpx - SFTP for Claude Code")
	fmt.Fprintln(e.stdout, "Folder sync over ssh. The local folder is the master; auto-sync only uploads.")
	fmt.Fprintln(e.stdout)
	fmt.Fprintln(e.stdout, "Commands:")
	for _, d := range docs {
		summary := d.summary
		if !isBuilt(d) {
			summary += fmt.Sprintf(" (part %d)", d.part)
		}
		fmt.Fprintf(e.stdout, "  %-8s %s\n", d.name, summary)
	}
	fmt.Fprintln(e.stdout)
	fmt.Fprintln(e.stdout, `Run "sftpx <command> --help" for the usage and an example.`)
	fmt.Fprintln(e.stdout, "Example: sftpx init --host srv --remote-path /var/www/project")
}

func (e *env) usage(d cmdDoc) {
	fmt.Fprintf(e.stdout, "usage: %s\n%s\nexample: %s\n", d.usage, d.summary, d.example)
	if d.name == "up" || d.name == "down" {
		fmt.Fprint(e.stdout, syncFlagsHelp)
	}
}

// isBuilt: parts 1 to 6 are built; the commands of later parts print "not built yet".
func isBuilt(d cmdDoc) bool {
	return d.part <= 6
}

func lookupDoc(name string) (cmdDoc, bool) {
	for _, d := range docs {
		if d.name == name {
			return d, true
		}
	}
	return cmdDoc{}, false
}

func nearest(word string) string {
	if word == "" {
		return ""
	}
	for _, builtOnly := range []bool{true, false} {
		for _, d := range docs {
			if (!builtOnly || isBuilt(d)) && strings.HasPrefix(d.name, word) {
				return d.name
			}
		}
	}
	for _, builtOnly := range []bool{true, false} {
		best, bestDist := "", min(3, len(word))
		for _, d := range docs {
			if builtOnly && !isBuilt(d) {
				continue
			}
			if dist := levenshtein(word, d.name); dist < bestDist {
				best, bestDist = d.name, dist
			}
		}
		if best != "" {
			return best
		}
	}
	return ""
}

func levenshtein(a, b string) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
}

func hasHelp(args []string) bool {
	for _, a := range args {
		if a == "--help" || a == "-h" {
			return true
		}
	}
	return false
}

func newFlags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

// parseArgs accepts flags before, between and after the positional arguments.
func parseArgs(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		rest := fs.Args()
		if len(rest) == 0 {
			return pos, nil
		}
		pos = append(pos, rest[0])
		args = rest[1:]
	}
}

func (e *env) argErr(cmd string, fs *flag.FlagSet, args []string, err error) (int, error) {
	if errors.Is(err, flag.ErrHelp) {
		d, _ := lookupDoc(cmd)
		e.usage(d)
		return 0, nil
	}
	msg := err.Error()
	if name, ok := strings.CutPrefix(msg, "flag provided but not defined: -"); ok {
		msg = unknownOption(fs, typedOption(args, name), name)
	} else if name, ok := strings.CutPrefix(msg, "flag needs an argument: -"); ok {
		msg = typedOption(args, name) + " needs a value"
	} else if m := badValue.FindStringSubmatch(msg); m != nil {
		msg = fmt.Sprintf("invalid value %s for %s", m[1], typedOption(args, m[2]))
	}
	return 2, fmt.Errorf("%s (see: sftpx %s --help)", msg, cmd)
}

var badValue = regexp.MustCompile(`^invalid (?:boolean )?value (".*") for (?:flag )?-([^:]+):`)

// typedOption returns the option as the user wrote it, because flag reports every option with one dash.
func typedOption(args []string, name string) string {
	for _, a := range args {
		bare, _, _ := strings.Cut(a, "=")
		if strings.HasPrefix(bare, "-") && strings.TrimLeft(bare, "-") == name {
			return bare
		}
	}
	return "--" + name
}

func unknownOption(fs *flag.FlagSet, typed, name string) string {
	msg := "unknown option " + typed
	var valid []string
	near, nearDist := "", 3
	fs.VisitAll(func(f *flag.Flag) {
		valid = append(valid, "--"+f.Name)
		if d := levenshtein(name, f.Name); d < nearDist {
			near, nearDist = f.Name, d
		}
	})
	switch {
	case near != "":
		return msg + fmt.Sprintf(", did you mean --%s?", near)
	case len(valid) == 0:
		return msg + ", this command has no options"
	}
	return msg + ", valid options: " + strings.Join(valid, ", ")
}

func (e *env) cmdVersion(args []string) (int, error) {
	fs := newFlags("version")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return e.argErr("version", fs, args, err)
	}
	if len(pos) > 0 {
		return 2, errors.New("version takes no path (see: sftpx version --help)")
	}
	fmt.Fprintf(e.stdout, "sftpx %s (%s)\n", Version, BuildDate)
	return 0, nil
}

func workDir() string {
	wd, err := os.Getwd()
	if err != nil {
		return "."
	}
	return wd
}
