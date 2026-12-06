package cli

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sftpx/internal/browse"
	"sftpx/internal/config"
	"sftpx/internal/ignore"
	"sftpx/internal/scan"
	"sftpx/internal/term"
	"sftpx/internal/transport"
	"sftpx/internal/xfer"
)

func TestWantBrowse(t *testing.T) {
	cases := []struct {
		name                     string
		cfg, stdin, stdout, hook bool
		want                     bool
	}{
		{"terminals with a config", true, true, true, false, true},
		{"stdout is a pipe", true, true, false, false, false},
		{"stdin is a pipe", true, false, true, false, false},
		{"no config", false, true, true, false, false},
		{"no config, hook", false, false, false, true, false},
		{"hook with a config", true, false, false, true, true},
	}
	for _, c := range cases {
		if got := wantBrowse(c.cfg, c.stdin, c.stdout, c.hook); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestHintPathQuotesOnlyWhenNeeded(t *testing.T) {
	cases := map[string]string{
		"app":       "app",
		"app/a.php": "app/a.php",
		"a b":       "'a b'",
		"it's":      `'it'\''s'`,
		"$(x)":      "'$(x)'",
	}
	for in, want := range cases {
		if got := hintPath(in); got != want {
			t.Errorf("hintPath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestOpenErrNamesANonTerminal(t *testing.T) {
	if got := openErr(term.ErrNotTerminal); got.Error() != "stdin and stdout must both be a terminal" {
		t.Errorf("not a terminal: %q", got)
	}
	reason := &term.NoRawError{Reason: `TERM is "dumb" or not set`}
	if got := openErr(reason); got != error(reason) {
		t.Errorf("a NoRawError must pass through unchanged, got %v", got)
	}
}

func TestDirErrorKindsBecomeTheirWords(t *testing.T) {
	l := &dirLister{describe: "srv:/var/www/project"}
	raw := []byte("USER\talex\x00")
	cases := []struct {
		kind, detail string
		dir          string
		wantKind     string
		wantText     string
	}{
		{"missing-root", "", "app", "missing-root", "remote folder does not exist: srv:/var/www/project" + missingRootHint},
		{"not-folder", "", "app/x", "not-folder", "not a folder on the server: app/x (srv:/var/www/project)"},
		{"is-file", "", "app/x.php", "is-file", "not a folder on the server: app/x.php (srv:/var/www/project). To get a file: sftpx down app/x.php"},
		{"denied", "root", "app", "denied", "cannot read app (owner root, you are alex)"},
		{"link", "", "app", "link", "refused: app leads outside srv:/var/www/project or through a link"},
		{"outside", "", "app", "outside", "refused: app leads outside srv:/var/www/project or through a link"},
		{"cut", "the listing of app was cut short", "app", "failed", "the listing of app was cut short"},
	}
	for _, c := range cases {
		err := l.refusal(&scan.DirError{Kind: c.kind, Detail: c.detail}, raw, c.dir)
		var de *browse.DirErr
		if !errors.As(err, &de) {
			t.Fatalf("%s: %v is not a DirErr", c.kind, err)
		}
		if de.Kind != c.wantKind || de.Text != c.wantText {
			t.Errorf("%s: got kind %q text %q, want %q %q", c.kind, de.Kind, de.Text, c.wantKind, c.wantText)
		}
	}
}

// countingRemote counts the ssh processes (Remote.Run calls) that a Conn starts.
type countingRemote struct {
	transport.Remote
	runs int
}

func (c *countingRemote) Run(ctx context.Context, script string, stdin io.Reader, stdout, stderr io.Writer) error {
	c.runs++
	return c.Remote.Run(ctx, script, stdin, stdout, stderr)
}

func TestConnListerUsesOneProcessForTheSession(t *testing.T) {
	t.Setenv(transport.FakeEnv, "1")
	root := t.TempDir()
	for _, d := range []string{"app", "lib"} {
		if err := os.Mkdir(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	base, err := transport.New(&config.Config{Host: "srv", RemotePath: filepath.ToSlash(root)})
	if err != nil {
		t.Skipf("no fake remote here: %v", err)
	}
	counter := &countingRemote{Remote: base}
	conn := transport.NewConn(counter, transport.ConnEvents{})
	l := &dirLister{
		run: func(ctx context.Context, script string, out io.Writer) error {
			return conn.Run(ctx, script, nil, out, nil)
		},
		rootPath: base.Path(),
		describe: base.Describe(),
		cap:      100,
		matcher:  ignore.New(nil),
	}
	for i := 0; i < 5; i++ {
		d, err := l.List(context.Background(), ".")
		if err != nil {
			t.Fatalf("listing %d: %v", i, err)
		}
		if len(d.Entries) != 2 {
			t.Fatalf("listing %d has %d entries", i, len(d.Entries))
		}
	}
	if counter.runs != 1 {
		t.Errorf("5 listings started %d ssh processes, want 1", counter.runs)
	}
	conn.Close()
	if _, err := l.List(context.Background(), "app"); err != nil {
		t.Fatal(err)
	}
	if counter.runs != 2 {
		t.Errorf("after Close the next listing started %d processes in all, want 2", counter.runs)
	}
}

func TestStreamPlanIsPrintedWithItsHeaderAndQuestion(t *testing.T) {
	plan := xfer.Plan{Dir: xfer.Down, Mode: "stream", Send: []xfer.Item{{Path: "routes/web.php", Size: 5}}}
	var out bytes.Buffer
	printPlan(&out, plan, "srv:/var/www/project/app", xfer.Down, false)
	text := out.String()
	for _, want := range []string{"stream mode, 1 file(s)", "note: stream mode: nothing is there yet, everything is taken, nothing is compared", "routes/web.php"} {
		if !strings.Contains(text, want) {
			t.Errorf("plan lacks %q:\n%s", want, text)
		}
	}
	q := question(plan, "srv:/var/www/project/app", xfer.Down, false)
	if !strings.Contains(q, "get 1 file(s), 5 B from srv:/var/www/project/app? [y/N] ") {
		t.Errorf("question %q", q)
	}
}

func TestReadYesAcceptsOnlyYes(t *testing.T) {
	for in, want := range map[string]bool{"y\n": true, "Y\n": true, "yes\n": true, "n\n": false, "\n": false, "": false, "yep\n": false} {
		if got := readYes(bufio.NewReader(strings.NewReader(in))); got != want {
			t.Errorf("answer %q: got %v, want %v", in, got, want)
		}
	}
}

// fakeTTY stands for a terminal stdin in tests: only the type is looked at, like the *os.File check of a real run.
type fakeTTY struct{ io.Reader }

func fakeTerminals(t *testing.T) {
	t.Helper()
	old := terminalCheck
	terminalCheck = func(v any) bool { _, ok := v.(*fakeTTY); return ok }
	t.Cleanup(func() { terminalCheck = old })
	t.Setenv("SFTPX_TEST_TTY", "")
}

// downloadProject makes a project that reads a fake remote with one file and enters it.
func downloadProject(t *testing.T) (proj string) {
	t.Helper()
	t.Setenv(transport.FakeEnv, "1")
	if _, err := transport.New(&config.Config{Host: "srv", RemotePath: t.TempDir()}); err != nil {
		t.Skipf("no fake remote here: %v", err)
	}
	remote := t.TempDir()
	if err := os.WriteFile(filepath.Join(remote, "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	proj = t.TempDir()
	if err := os.MkdirAll(filepath.Join(proj, ".sftpx"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := `{"host":"srv","remotePath":"` + filepath.ToSlash(remote) + `"}`
	if err := os.WriteFile(filepath.Join(proj, ".sftpx", "config.json"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(proj); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chdir(old) })
	return proj
}

func TestPickedDownloadAsksThePickerStdinNotTheWrappedOne(t *testing.T) {
	fakeTerminals(t)
	e := &env{stdin: &fakeTTY{strings.NewReader("")}}
	picked, opts := pickedDownload(e, []byte("n\n"), "app")
	if !opts.tty || !opts.confirm || opts.where != "app" {
		t.Errorf("options %+v: a terminal stdin must give tty, confirm and where", opts)
	}
	if interactive(picked.stdin) {
		t.Error("the wrapped stdin is a terminal: this test no longer shows why the original must be asked")
	}
	if line, _ := bufio.NewReader(picked.stdin).ReadString('\n'); line != "n\n" {
		t.Errorf("the leftover keys are not the first input: %q", line)
	}

	pipe := &env{stdin: strings.NewReader("")}
	if _, o := pickedDownload(pipe, nil, "app"); o.tty {
		t.Error("a piped stdin must not count as a terminal (design 7.2 item 4)")
	}
}

func TestPickedDownloadFromARealTerminalAsksTheQuestion(t *testing.T) {
	fakeTerminals(t)
	downloadProject(t)
	var out, errb bytes.Buffer
	e := &env{stdin: &fakeTTY{strings.NewReader("")}, stdout: &out, stderr: &errb}
	picked, opts := pickedDownload(e, []byte("n\n"), "")
	code, err := picked.runSync(context.Background(), xfer.Down, opts, nil)
	if code != 0 || err != nil {
		t.Fatalf("exit %d, err %v; stdout %q stderr %q", code, err, out.String(), errb.String())
	}
	if !strings.Contains(errb.String(), "[y/N]") || !strings.Contains(out.String(), "cancelled, nothing was changed") {
		t.Errorf("no question or no cancel line: stdout %q stderr %q", out.String(), errb.String())
	}
	if _, err := os.Stat("a.txt"); err == nil {
		t.Error("answer n still downloaded")
	}
}

func TestPickedDownloadAnsweredYesDownloads(t *testing.T) {
	fakeTerminals(t)
	downloadProject(t)
	var out, errb bytes.Buffer
	e := &env{stdin: &fakeTTY{strings.NewReader("")}, stdout: &out, stderr: &errb}
	picked, opts := pickedDownload(e, []byte("y\n"), "")
	if code, err := picked.runSync(context.Background(), xfer.Down, opts, nil); code != 0 || err != nil {
		t.Fatalf("exit %d, err %v; stdout %q stderr %q", code, err, out.String(), errb.String())
	}
	if data, err := os.ReadFile("a.txt"); err != nil || string(data) != "hello" {
		t.Errorf("the file did not arrive: %q %v", data, err)
	}
}

func TestPickedDownloadFromAPipeNeedsConfirmation(t *testing.T) {
	fakeTerminals(t)
	downloadProject(t)
	var out, errb bytes.Buffer
	e := &env{stdin: strings.NewReader(""), stdout: &out, stderr: &errb}
	picked, opts := pickedDownload(e, []byte("y\n"), "")
	code, err := picked.runSync(context.Background(), xfer.Down, opts, nil)
	if code != 2 || err == nil || !strings.Contains(err.Error(), "needs confirmation: add -y") {
		t.Errorf("exit %d, err %v: a pipe must not be asked", code, err)
	}
	if _, err := os.Stat("a.txt"); err == nil {
		t.Error("a pipe downloaded without -y")
	}
}

func TestCwdPathIsRelativeToTheCurrentFolder(t *testing.T) {
	proj := downloadProject(t)
	sub := filepath.Join(proj, "app")
	if err := os.MkdirAll(filepath.Join(sub, "deep"), 0o755); err != nil {
		t.Fatal(err)
	}
	p, err := loadProject()
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct{ cwd, path, want string }{
		{proj, "app/sub", "app/sub"},
		{proj, ".", "."},
		{sub, "app/sub", "sub"},
		{sub, "app", "."},
		{sub, "other/x", "../other/x"},
		{filepath.Join(sub, "deep"), "app/sub", "../sub"},
	}
	for _, c := range cases {
		if err := os.Chdir(c.cwd); err != nil {
			t.Fatal(err)
		}
		if got := p.cwdPath(c.path); got != c.want {
			t.Errorf("from %s: cwdPath(%q) = %q, want %q", filepath.Base(c.cwd), c.path, got, c.want)
		}
	}
}

func TestPlainDownloadHintNamesAPathThatDownTakes(t *testing.T) {
	proj := downloadProject(t)
	sub := filepath.Join(proj, "app")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	p, err := loadProject()
	if err != nil {
		t.Fatal(err)
	}
	rem, err := p.connect()
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct{ cwd, dir, want string }{
		{proj, "app/sub", "download: sftpx down app/sub -y "},
		{sub, "app/sub", "download: sftpx down sub -y "},
		{sub, "app", "download: sftpx down . -y "},
		{sub, ".", "download: sftpx down -y "},
	}
	for _, c := range cases {
		if err := os.Chdir(c.cwd); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		e := &env{stdout: &out}
		e.writeBrowsePlain(rem, c.dir, browse.Dir{Owner: "alex", Writable: true}, p.cwdPath)
		if !strings.Contains(out.String(), c.want) {
			t.Errorf("from %s, folder %s:\n%s\nwant a line with %q", filepath.Base(c.cwd), c.dir, out.String(), c.want)
		}
	}
}

func TestIsFileHintUsesThePathFromTheCurrentFolder(t *testing.T) {
	l := &dirLister{describe: "srv:/var/www/project", cwdPath: func(p string) string { return "../" + p }}
	err := l.refusal(&scan.DirError{Kind: "is-file"}, []byte("USER\talex\x00"), "app/x y.php")
	var de *browse.DirErr
	if !errors.As(err, &de) || !strings.HasSuffix(de.Text, "To get a file: sftpx down '../app/x y.php'") {
		t.Errorf("hint %v", err)
	}
}
