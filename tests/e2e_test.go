package tests

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

var binPath string

func TestMain(m *testing.M) {
	if runtime.GOOS == "windows" {
		if err := checkSmokeArea(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	if exe := os.Getenv("SFTPX_EXE"); exe != "" {
		binPath = exe
		os.Exit(m.Run())
	}
	dir, err := os.MkdirTemp("", "sftpx-e2e-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	name := "sftpx"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	binPath = filepath.Join(dir, name)
	build := exec.Command("go", "build", "-o", binPath, "./cmd/sftpx")
	build.Dir = ".."
	build.Stderr = os.Stderr
	if err := build.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "build failed:", err)
		os.RemoveAll(dir)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// checkSmokeArea keeps the Windows run inside the smoke folder: TMP and TEMP must point there, so
// that t.TempDir and every sandbox stay out of the real profile. The fake remote needs Git's bash.
func checkSmokeArea() error {
	if os.Getenv("SFTPX_FAKE_REMOTE") != "1" {
		return fmt.Errorf("refusing to run: set SFTPX_FAKE_REMOTE=1 (the Windows tests never connect to a server)")
	}
	if !strings.Contains(strings.ToLower(os.TempDir()), "sftpx-smoke") {
		return fmt.Errorf("refusing to run: os.TempDir() is %s, which is not a sftpx-smoke folder (set TMP and TEMP first)", os.TempDir())
	}
	if _, err := exec.LookPath("bash"); err != nil {
		return fmt.Errorf("bash is not on PATH: the fake remote needs Git for Windows' bash")
	}
	return nil
}

type sandbox struct {
	home   string
	proj   string
	remote string
}

func newSandbox(t *testing.T) sandbox {
	t.Helper()
	base := t.TempDir()
	s := sandbox{home: filepath.Join(base, "home"), proj: filepath.Join(base, "proj"), remote: filepath.Join(base, "remote")}
	for _, d := range []string{s.home, s.proj, s.remote} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

type result struct {
	out  string
	err  string
	code int
}

func (s sandbox) run(t *testing.T, dir string, args ...string) result {
	t.Helper()
	return s.runWith(t, dir, true, args...)
}

func (s sandbox) runWith(t *testing.T, dir string, fake bool, args ...string) result {
	t.Helper()
	cmd := exec.Command(binPath, args...)
	cmd.Dir = dir
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "SFTPX_FAKE_REMOTE=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "HOME="+s.home, "USERPROFILE="+s.home)
	if fake {
		cmd.Env = append(cmd.Env, "SFTPX_FAKE_REMOTE=1")
	}
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	code := 0
	if err := cmd.Run(); err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatal(err)
		}
		code = ee.ExitCode()
	}
	return result{out: out.String(), err: errb.String(), code: code}
}

func (s sandbox) initProject(t *testing.T) {
	t.Helper()
	if r := s.run(t, s.proj, "init", "--host", "srv", "--remote-path", s.remote); r.code != 0 {
		t.Fatalf("init failed (%d): %s", r.code, r.err)
	}
}

func putFile(t *testing.T, path, content string, mtime int64) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if mtime != 0 {
		tm := time.Unix(mtime, 0)
		if err := os.Chtimes(path, tm, tm); err != nil {
			t.Fatal(err)
		}
	}
}

var statuses = []string{"same", "only local", "only remote", "local newer", "remote newer", "size differs", "skipped (symlink)"}

// statusOf returns the status printed on the table row whose path column is path.
func statusOf(t *testing.T, out, path string) string {
	t.Helper()
	for _, line := range strings.Split(out, "\n") {
		if !strings.HasSuffix(line, path) && !strings.HasSuffix(line, path+" !ro") {
			continue
		}
		for _, s := range statuses {
			if strings.HasPrefix(line, s) {
				return s
			}
		}
	}
	t.Fatalf("no row for %q in:\n%s", path, out)
	return ""
}

type jsonFile struct {
	Path   string          `json:"path"`
	Status string          `json:"status"`
	Local  json.RawMessage `json:"local"`
	Remote json.RawMessage `json:"remote"`
}

type jsonReport struct {
	Project    string         `json:"project"`
	Remote     string         `json:"remote"`
	RemoteUser string         `json:"remoteUser"`
	Files      []jsonFile     `json:"files"`
	Summary    map[string]int `json:"summary"`
}

func isJSONNull(raw json.RawMessage) bool {
	return len(raw) == 0 || string(raw) == "null"
}

func TestVersion(t *testing.T) {
	r := newSandbox(t).run(t, t.TempDir(), "version")
	if r.code != 0 || !strings.HasPrefix(r.out, "sftpx ") {
		t.Fatalf("code %d out %q", r.code, r.out)
	}
}

func TestInitWritesThreeThingsAndIsIdempotent(t *testing.T) {
	s := newSandbox(t)
	r := s.run(t, s.proj, "init", "--host", "srv", "--remote-path", s.remote)
	if r.code != 0 {
		t.Fatalf("init code %d: %s", r.code, r.err)
	}
	if !strings.Contains(r.out, "wrote .sftpx/config.json") || strings.Contains(r.out, s.proj) {
		t.Errorf("init printed %q, want project-relative paths", r.out)
	}
	for _, p := range []string{
		filepath.Join(s.proj, ".sftpx", "config.json"),
		filepath.Join(s.proj, ".sftpx", ".gitignore"),
		filepath.Join(s.home, ".sftpx", "projects"),
	} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("missing %s: %v", p, err)
		}
	}
	gi, _ := os.ReadFile(filepath.Join(s.proj, ".sftpx", ".gitignore"))
	if string(gi) != "*\n" {
		t.Errorf(".gitignore = %q", gi)
	}
	before, _ := os.ReadFile(filepath.Join(s.proj, ".sftpx", "config.json"))

	again := s.run(t, s.proj, "init", "--host", "other", "--remote-path", "/elsewhere")
	if again.code != 0 || !strings.Contains(again.out, "exists, not changed") {
		t.Fatalf("second init: code %d out %q", again.code, again.out)
	}
	after, _ := os.ReadFile(filepath.Join(s.proj, ".sftpx", "config.json"))
	if !bytes.Equal(before, after) {
		t.Error("second init changed the config")
	}
	projects, _ := os.ReadFile(filepath.Join(s.home, ".sftpx", "projects"))
	if n := strings.Count(string(projects), `"path"`); n != 1 {
		t.Errorf("registry holds %d entries, want 1:\n%s", n, projects)
	}
}

func TestInitWithoutFlagsAndTerminalFails(t *testing.T) {
	s := newSandbox(t)
	r := s.run(t, s.proj, "init")
	if r.code != 2 || !strings.Contains(r.err, "init needs --host and --remote-path (no terminal to ask)") {
		t.Fatalf("code %d err %q", r.code, r.err)
	}
}

func TestLsAndDiffStatuses(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	const base = 1764600000
	putFile(t, filepath.Join(s.proj, "same.txt"), "abc", base)
	putFile(t, filepath.Join(s.remote, "same.txt"), "abc", base)
	putFile(t, filepath.Join(s.proj, "newer.txt"), "abc", base+100)
	putFile(t, filepath.Join(s.remote, "newer.txt"), "abc", base)
	putFile(t, filepath.Join(s.proj, "older.txt"), "abc", base)
	putFile(t, filepath.Join(s.remote, "older.txt"), "abc", base+100)
	putFile(t, filepath.Join(s.proj, "size.txt"), "abcde", base)
	putFile(t, filepath.Join(s.remote, "size.txt"), "abc", base)
	putFile(t, filepath.Join(s.proj, "only-local.txt"), "x", base)
	putFile(t, filepath.Join(s.remote, "only-remote.txt"), "x", base)
	linked := os.Symlink("same.txt", filepath.Join(s.proj, "link.txt")) == nil
	if !linked {
		t.Log("symlinks cannot be created here: the skipped (symlink) row is not checked")
	}

	ls := s.run(t, s.proj, "ls")
	if ls.code != 0 {
		t.Fatalf("ls code %d: %s", ls.code, ls.err)
	}
	want := [][2]string{
		{"same.txt", "same"},
		{"newer.txt", "local newer"},
		{"older.txt", "remote newer"},
		{"size.txt", "size differs"},
		{"only-local.txt", "only local"},
		{"only-remote.txt", "only remote"},
	}
	if linked {
		want = append(want, [2]string{"link.txt", "skipped (symlink)"})
	}
	for _, w := range want {
		if got := statusOf(t, ls.out, w[0]); got != w[1] {
			t.Errorf("%s: status %q, want %q", w[0], got, w[1])
		}
	}
	summary := "6 files: 1 same, 1 only local, 1 only remote, 1 local newer, 1 remote newer, 1 size differs"
	if linked {
		summary = "7 files: 1 same, 1 only local, 1 only remote, 1 local newer, 1 remote newer, 1 size differs, 1 skipped (symlink)"
	}
	if got := lastLine(ls.out); got != summary {
		t.Errorf("ls summary %q, want %q", got, summary)
	}

	d := s.run(t, s.proj, "diff")
	if d.code != 1 {
		t.Errorf("diff code %d, want 1", d.code)
	}
	if strings.Contains(d.out, "same.txt") {
		t.Errorf("diff lists an equal file:\n%s", d.out)
	}
	if strings.Contains(d.out, "link.txt") {
		t.Errorf("diff lists a symlink:\n%s", d.out)
	}
	if got := lastLine(d.out); got != summary {
		t.Errorf("diff summary %q, want %q", got, summary)
	}
}

func lastLine(out string) string {
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	return lines[len(lines)-1]
}

func TestDiffJSONListsOnlyDifferingFiles(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	const base = 1764600000
	putFile(t, filepath.Join(s.proj, "same.txt"), "abc", base)
	putFile(t, filepath.Join(s.remote, "same.txt"), "abc", base)
	putFile(t, filepath.Join(s.proj, "newer.txt"), "abc", base+100)
	putFile(t, filepath.Join(s.remote, "newer.txt"), "abc", base)
	putFile(t, filepath.Join(s.proj, "only-local.txt"), "x", base)
	r := s.run(t, s.proj, "diff", "--json")
	if r.code != 1 {
		t.Fatalf("diff --json code %d, want 1: %s", r.code, r.err)
	}
	var rep jsonReport
	if err := json.Unmarshal([]byte(r.out), &rep); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, r.out)
	}
	got := map[string]string{}
	for _, f := range rep.Files {
		got[f.Path] = f.Status
	}
	if len(got) != 2 || got["newer.txt"] != "local newer" || got["only-local.txt"] != "only local" {
		t.Errorf("files = %v", got)
	}
	if rep.Project != filepath.Base(s.proj) || !strings.HasPrefix(rep.Remote, "srv:") || rep.RemoteUser == "" {
		t.Errorf("project %q remote %q remoteUser %q", rep.Project, rep.Remote, rep.RemoteUser)
	}
	for _, f := range rep.Files {
		switch f.Path {
		case "newer.txt":
			if isJSONNull(f.Local) || isJSONNull(f.Remote) {
				t.Errorf("newer.txt: local %s remote %s, want two objects", f.Local, f.Remote)
			}
		case "only-local.txt":
			if isJSONNull(f.Local) || string(f.Remote) != "null" {
				t.Errorf("only-local.txt: local %s remote %s, want an object and null", f.Local, f.Remote)
			}
		}
	}
	want := map[string]int{"total": 3, "same": 1, "local newer": 1, "only local": 1}
	for k, v := range want {
		if rep.Summary[k] != v {
			t.Errorf("summary[%s] = %d, want %d (summary %v)", k, rep.Summary[k], v, rep.Summary)
		}
	}
}

func TestPathMatchingNothingExitsTwo(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	putFile(t, filepath.Join(s.proj, "debug.log"), "1", 0)
	putFile(t, filepath.Join(s.proj, "a.txt"), "1", 0)
	putFile(t, filepath.Join(s.remote, "a.txt"), "1", 0)
	for _, args := range [][]string{{"diff", "nosuch.txt"}, {"ls", "subb"}, {"ls", "debug.log"}, {"diff", "debug.log"}, {"ls", "nosuch.txt", "--remote"}} {
		r := s.run(t, s.proj, args...)
		if r.code != 2 || !strings.Contains(r.err, "note: no file matches: "+args[1]) {
			t.Errorf("%v: code %d err %q", args, r.code, r.err)
		}
		if r.out != "" {
			t.Errorf("%v printed output:\n%s", args, r.out)
		}
	}
}

func TestDiffEqualFoldersExitsZero(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	const base = 1764600000
	putFile(t, filepath.Join(s.proj, "a.txt"), "1", base)
	putFile(t, filepath.Join(s.remote, "a.txt"), "1", base)
	putFile(t, filepath.Join(s.proj, "b.txt"), "22", base)
	putFile(t, filepath.Join(s.remote, "b.txt"), "22", base)
	r := s.run(t, s.proj, "diff")
	if r.code != 0 || !strings.Contains(r.out, "all 2 files are the same") {
		t.Fatalf("code %d out %q", r.code, r.out)
	}
}

func TestLsJSONMatchesTable(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	const base = 1764600000
	putFile(t, filepath.Join(s.proj, "same.txt"), "abc", base)
	putFile(t, filepath.Join(s.remote, "same.txt"), "abc", base)
	putFile(t, filepath.Join(s.proj, "only-local.txt"), "x", base)
	r := s.run(t, s.proj, "ls", "--json")
	if r.code != 0 {
		t.Fatalf("code %d: %s", r.code, r.err)
	}
	var rep jsonReport
	if err := json.Unmarshal([]byte(r.out), &rep); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, r.out)
	}
	got := map[string]string{}
	for _, f := range rep.Files {
		got[f.Path] = f.Status
	}
	if got["same.txt"] != "same" || got["only-local.txt"] != "only local" || len(got) != 2 {
		t.Errorf("files = %v", got)
	}
	if rep.Summary["total"] != 2 || rep.Summary["same"] != 1 {
		t.Errorf("summary = %v", rep.Summary)
	}
}

func TestOddFileNames(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	const base = 1764600000
	names := []string{"my file.txt", "ünï.txt"}
	if runtime.GOOS != "windows" {
		names = append(names, `quote"s.txt`)
	}
	for _, n := range names {
		putFile(t, filepath.Join(s.proj, n), "x", base)
		putFile(t, filepath.Join(s.remote, n), "x", base)
	}
	ls := s.run(t, s.proj, "ls")
	if ls.code != 0 {
		t.Fatalf("ls code %d: %s", ls.code, ls.err)
	}
	for _, n := range names {
		if got := statusOf(t, ls.out, n); got != "same" {
			t.Errorf("%q: status %q, want same", n, got)
		}
	}
	r := s.run(t, s.proj, "ls", "--json")
	var rep jsonReport
	if err := json.Unmarshal([]byte(r.out), &rep); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, r.out)
	}
	found := map[string]string{}
	for _, f := range rep.Files {
		found[f.Path] = f.Status
	}
	for _, n := range names {
		if found[n] != "same" {
			t.Errorf("%q: JSON status %q, want same (%v)", n, found[n], found)
		}
	}
	if rep.Summary["same"] != len(names) || rep.Summary["total"] != len(names) {
		t.Errorf("summary = %v, want %d same", rep.Summary, len(names))
	}
}

func TestIgnoredFilesNeverListed(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	putFile(t, filepath.Join(s.proj, "node_modules", "x.js"), "1", 0)
	putFile(t, filepath.Join(s.proj, "debug.log"), "1", 0)
	putFile(t, filepath.Join(s.proj, "keep.txt"), "1", 0)
	putFile(t, filepath.Join(s.remote, "node_modules", "y.js"), "1", 0)
	r := s.run(t, s.proj, "ls")
	if strings.Contains(r.out, "node_modules") || strings.Contains(r.out, "debug.log") {
		t.Errorf("ignored file listed:\n%s", r.out)
	}
	if !strings.Contains(r.out, "keep.txt") {
		t.Errorf("keep.txt missing:\n%s", r.out)
	}
}

func TestPathArgumentLimitsRows(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	putFile(t, filepath.Join(s.proj, "a", "one.txt"), "1", 0)
	putFile(t, filepath.Join(s.proj, "b.txt"), "1", 0)
	r := s.run(t, s.proj, "ls", "a")
	if r.code != 0 || !strings.Contains(r.out, "a/one.txt") || strings.Contains(r.out, "b.txt") {
		t.Errorf("code %d out:\n%s", r.code, r.out)
	}
	outside := s.run(t, s.proj, "ls", "..")
	if outside.code != 2 || !strings.Contains(outside.err, "outside the project") {
		t.Errorf("code %d err %q", outside.code, outside.err)
	}
	outsideDiff := s.run(t, s.proj, "diff", "../remote")
	if outsideDiff.code != 2 {
		t.Errorf("diff outside: code %d", outsideDiff.code)
	}
}

func TestMissingRemoteFolder(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	putFile(t, filepath.Join(s.proj, "a.txt"), "1", 0)
	putFile(t, filepath.Join(s.proj, "b.txt"), "1", 0)
	if err := os.RemoveAll(s.remote); err != nil {
		t.Fatal(err)
	}
	r := s.run(t, s.proj, "ls")
	if r.code != 0 || !strings.Contains(r.err, "remote folder does not exist yet") {
		t.Fatalf("code %d err %q", r.code, r.err)
	}
	if statusOf(t, r.out, "a.txt") != "only local" || statusOf(t, r.out, "b.txt") != "only local" {
		t.Errorf("rows:\n%s", r.out)
	}
}

func TestReadOnlyRemoteFile(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a non-root user on a Unix system")
	}
	s := newSandbox(t)
	s.initProject(t)
	const base = 1764600000
	putFile(t, filepath.Join(s.proj, "ro.txt"), "abc", base)
	putFile(t, filepath.Join(s.remote, "ro.txt"), "abc", base)
	if err := os.Chmod(filepath.Join(s.remote, "ro.txt"), 0o444); err != nil {
		t.Fatal(err)
	}
	r := s.run(t, s.proj, "ls")
	if !strings.Contains(r.out, "ro.txt !ro") {
		t.Errorf("no !ro mark:\n%s", r.out)
	}
	j := s.run(t, s.proj, "ls", "--json")
	if !strings.Contains(j.out, `"writable": false`) {
		t.Errorf("writable not false:\n%s", j.out)
	}
}

func TestStatusWorksWithoutServer(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	r := s.run(t, s.proj, "status")
	if r.code != 0 || !strings.Contains(r.out, "srv:") {
		t.Fatalf("code %d out %q", r.code, r.out)
	}
	j := s.run(t, s.proj, "status", "--json")
	if j.code != 0 || !json.Valid([]byte(j.out)) {
		t.Fatalf("status --json code %d invalid:\n%s", j.code, j.out)
	}
}

func TestBrowseWithoutTerminalRefused(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	r := s.run(t, s.proj, "browse")
	if r.code != 2 || !strings.Contains(r.err, "browse needs a terminal") {
		t.Fatalf("code %d err %q", r.code, r.err)
	}
}

func TestUnknownConfigKeyNamed(t *testing.T) {
	s := newSandbox(t)
	putFile(t, filepath.Join(s.proj, ".sftpx", "config.json"), `{"host":"srv","remotePath":"/x","bogus":1}`, 0)
	r := s.run(t, s.proj, "ls")
	if r.code != 2 || !strings.Contains(r.err, `"bogus"`) {
		t.Fatalf("code %d err %q", r.code, r.err)
	}
}

func TestUnknownFlagNamesNearestForm(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	typo := s.run(t, s.proj, "ls", "--remot")
	if typo.code != 2 || !strings.Contains(typo.err, "unknown option --remot, did you mean --remote?") {
		t.Errorf("typo: code %d err %q", typo.code, typo.err)
	}
	bogus := s.run(t, s.proj, "ls", "--bogus")
	if bogus.code != 2 || !strings.Contains(bogus.err, "unknown option --bogus, valid options: --json, --remote") {
		t.Errorf("bogus: code %d err %q", bogus.code, bogus.err)
	}
}

func TestStatusDoesNotConnect(t *testing.T) {
	s := newSandbox(t)
	putFile(t, filepath.Join(s.proj, ".sftpx", "config.json"), `{"host":"no-such-host.invalid","remotePath":"/x"}`, 0)
	r := s.runWith(t, s.proj, false, "status")
	if r.code != 0 || !strings.Contains(r.out, "no-such-host.invalid:/x") {
		t.Fatalf("code %d out %q err %q", r.code, r.out, r.err)
	}
	j := s.runWith(t, s.proj, false, "status", "--json")
	if j.code != 0 || !json.Valid([]byte(j.out)) {
		t.Fatalf("status --json code %d out %q err %q", j.code, j.out, j.err)
	}
}

func TestRemotePathWithSpaceAndQuote(t *testing.T) {
	s := newSandbox(t)
	s.remote = filepath.Join(s.remote, "it's a dir")
	if err := os.MkdirAll(s.remote, 0o755); err != nil {
		t.Fatal(err)
	}
	s.initProject(t)
	const base = 1764600000
	putFile(t, filepath.Join(s.proj, "a.txt"), "abc", base)
	putFile(t, filepath.Join(s.remote, "a.txt"), "abc", base)
	r := s.run(t, s.proj, "ls")
	if r.code != 0 {
		t.Fatalf("ls code %d: %s", r.code, r.err)
	}
	if got := statusOf(t, r.out, "a.txt"); got != "same" {
		t.Errorf("status %q, want same:\n%s", got, r.out)
	}
	if strings.Contains(r.err, "does not exist") {
		t.Errorf("remote folder not found: %s", r.err)
	}
}

func TestDotArgumentDoesNotSkipLaterArguments(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	putFile(t, filepath.Join(s.proj, "a.txt"), "1", 0)
	putFile(t, filepath.Join(s.remote, "a.txt"), "1", 0)
	for _, cmd := range []string{"ls", "diff"} {
		outside := s.run(t, s.proj, cmd, ".", "../remote", "nosuch")
		if outside.code != 2 || !strings.Contains(outside.err, "outside the project") {
			t.Errorf("%s . ../remote nosuch: code %d err %q", cmd, outside.code, outside.err)
		}
		if outside.out != "" {
			t.Errorf("%s printed output for a bad argument:\n%s", cmd, outside.out)
		}
		missing := s.run(t, s.proj, cmd, ".", "nosuch")
		if missing.code != 2 || !strings.Contains(missing.err, "note: no file matches: nosuch") {
			t.Errorf("%s . nosuch: code %d err %q", cmd, missing.code, missing.err)
		}
	}
	whole := s.run(t, s.proj, "ls", ".", "a.txt")
	if whole.code != 0 || !strings.Contains(whole.out, "a.txt") {
		t.Errorf("ls . a.txt: code %d out %q err %q", whole.code, whole.out, whole.err)
	}
}

func TestHintsNameTheConfigFileThatWasRead(t *testing.T) {
	s := newSandbox(t)
	putFile(t, filepath.Join(s.proj, ".vscode", "sftp.json"), fmt.Sprintf(`{"host":"srv","remotePath":%q}`, filepath.ToSlash(s.remote)), 0)
	putFile(t, filepath.Join(s.proj, "a.txt"), "1", 0)
	putFile(t, filepath.Join(s.remote, "a.txt"), "1", 0)

	missing := s.run(t, s.proj, "ls", "nosuch")
	if missing.code != 2 || !strings.Contains(missing.err, `"ignore" list in .vscode/sftp.json`) || strings.Contains(missing.err, ".sftpx/config.json") {
		t.Errorf("no-match note: code %d err %q", missing.code, missing.err)
	}

	if runtime.GOOS == "windows" {
		return
	}
	script := filepath.Join(s.home, "fakessh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho boom >&2\nexit 255\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	putFile(t, filepath.Join(s.proj, ".vscode", "sftp.json"), fmt.Sprintf(`{"host":"srv","remotePath":"/x","sshPath":%q}`, script), 0)
	r := s.runWith(t, s.proj, false, "ls")
	if r.code != 1 || !strings.Contains(r.err, `check "host" in .vscode/sftp.json`) || strings.Contains(r.err, ".sftpx/config.json") {
		t.Errorf("connection hint: code %d err %q", r.code, r.err)
	}
}

func TestDiffWithoutFiles(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	r := s.run(t, s.proj, "diff")
	if r.code != 0 || strings.TrimSpace(r.out) != "no files to compare" {
		t.Errorf("code %d out %q", r.code, r.out)
	}
}

func TestSameCountSkipsSymlinks(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	const base = 1764600000
	putFile(t, filepath.Join(s.proj, "a.txt"), "1", base)
	putFile(t, filepath.Join(s.remote, "a.txt"), "1", base)
	if err := os.Symlink("a.txt", filepath.Join(s.proj, "link.txt")); err != nil {
		t.Skip("symlinks cannot be created here")
	}
	r := s.run(t, s.proj, "diff")
	if r.code != 0 || strings.TrimSpace(r.out) != "all 1 files are the same" {
		t.Errorf("code %d out %q", r.code, r.out)
	}
}

func TestMessagePrefixes(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)

	watch := s.run(t, s.proj, "browse")
	if watch.code != 2 || !strings.Contains(watch.err, "browse needs a terminal") {
		t.Errorf("watch: code %d err %q", watch.code, watch.err)
	}
	bad := s.run(t, s.proj, "ls", "..")
	if !strings.HasPrefix(bad.err, "sftpx: ") {
		t.Errorf("error line without prefix: %q", bad.err)
	}
	if err := os.RemoveAll(s.remote); err != nil {
		t.Fatal(err)
	}
	gone := s.run(t, s.proj, "ls")
	if !strings.HasPrefix(gone.err, "note: remote folder does not exist yet") {
		t.Errorf("missing-folder note: %q", gone.err)
	}
}

func TestUnknownCommandSuggestion(t *testing.T) {
	s := newSandbox(t)
	stat := s.run(t, s.proj, "stat")
	if stat.code != 2 || !strings.Contains(stat.err, `did you mean "status"?`) {
		t.Errorf("stat: code %d err %q", stat.code, stat.err)
	}
	far := s.run(t, s.proj, "zzzzzz")
	if far.code != 2 || !strings.Contains(far.err, "see sftpx --help") || strings.Contains(far.err, "did you mean") {
		t.Errorf("zzzzzz: code %d err %q", far.code, far.err)
	}
}

func TestOptionErrorsUseTheTypedForm(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	short := s.run(t, s.proj, "ls", "-x")
	if short.code != 2 || !strings.Contains(short.err, "unknown option -x,") {
		t.Errorf("-x: code %d err %q", short.code, short.err)
	}
	missing := s.run(t, s.proj, "init", "--host")
	if missing.code != 2 || !strings.Contains(missing.err, "--host needs a value") || strings.Contains(missing.err, "flag needs an argument") {
		t.Errorf("--host: code %d err %q", missing.code, missing.err)
	}
	badBool := s.run(t, s.proj, "ls", "--json=maybe")
	if badBool.code != 2 || !strings.Contains(badBool.err, `invalid value "maybe" for --json`) || strings.Contains(badBool.err, "for -json") {
		t.Errorf("--json=maybe: code %d err %q", badBool.code, badBool.err)
	}
	badInt := s.run(t, s.proj, "wait", "--timeout", "abc")
	if badInt.code != 2 || !strings.Contains(badInt.err, `invalid value "abc" for --timeout`) || strings.Contains(badInt.err, "flag -timeout") {
		t.Errorf("--timeout abc: code %d err %q", badInt.code, badInt.err)
	}
	badLog := s.run(t, s.proj, "log", "-n", "x")
	if badLog.code != 2 || !strings.Contains(badLog.err, `invalid value "x" for -n`) || strings.Contains(badLog.err, "flag -n") {
		t.Errorf("log -n x: code %d err %q", badLog.code, badLog.err)
	}
}
