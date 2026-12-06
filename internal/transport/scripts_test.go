package transport

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestPathExpr(t *testing.T) {
	cases := map[string]string{
		"~":          `"$HOME"`,
		"~/a b":      `"$HOME"/'a b'`,
		"/abs'quote": `'/abs'\''quote'`,
	}
	for in, want := range cases {
		if got := PathExpr(in); got != want {
			t.Errorf("PathExpr(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestScriptsHaveNoPlaceholderLeft(t *testing.T) {
	placeholder := regexp.MustCompile(`@[A-Z]+@`)
	scripts := map[string]string{
		"up":   UpScript("/x", "644", "755"),
		"down": DownScript("/x"),
		"sync": SyncListScript("/x", nil, true),
		"list": ListScript("/x"),
	}
	for name, s := range scripts {
		if m := placeholder.FindString(s); m != "" {
			t.Errorf("%s script still has %s", name, m)
		}
	}
}

func TestWriteUpHeaderOrdersRecords(t *testing.T) {
	var b bytes.Buffer
	recs := []UpRecord{
		{Type: 'f', Size: 3, Mtime: 10, Path: "a/x.txt"},
		{Type: 'r', Path: "a/b/c"},
		{Type: 'd', Path: "a"},
		{Type: 'r', Path: "a"},
	}
	if err := WriteUpHeader(&b, recs); err != nil {
		t.Fatal(err)
	}
	want := "4\nd\t0\t0\ta\x00f\t3\t10\ta/x.txt\x00r\t0\t0\ta/b/c\x00r\t0\t0\ta\x00"
	if b.String() != want {
		t.Errorf("header %q, want %q", b.String(), want)
	}
}

func TestCheckRemotePathRefusesBadPaths(t *testing.T) {
	for _, bad := range []string{"", "/abs", "a/../b", "..", "x\x00y"} {
		if CheckRemotePath(bad) == nil {
			t.Errorf("CheckRemotePath(%q) accepted it", bad)
		}
	}
	for _, good := range []string{"a", "dir/a b.txt", "x..y"} {
		if err := CheckRemotePath(good); err != nil {
			t.Errorf("CheckRemotePath(%q): %v", good, err)
		}
	}
}

func TestRecordWriterSplitsRecordsAndText(t *testing.T) {
	var recs []Record
	var text []string
	w := &RecordWriter{
		OnRecord: func(r Record) { recs = append(recs, r) },
		OnText:   func(s string) { text = append(text, s) },
	}
	for _, part := range []string{"banner\x00@sftpx\tOK\t5\t1700000000\tdir/a\tb.txt\x00", "@sftpx\tEN", "D\t3\x00tail"} {
		if _, err := w.Write([]byte(part)); err != nil {
			t.Fatal(err)
		}
	}
	w.Flush()
	wantRecs := []Record{
		{Kind: "OK", Fields: []string{"5", "1700000000", "dir/a\tb.txt"}},
		{Kind: "END", Fields: []string{"3"}},
	}
	if !reflect.DeepEqual(recs, wantRecs) {
		t.Errorf("records %#v", recs)
	}
	if !reflect.DeepEqual(text, []string{"banner", "tail"}) {
		t.Errorf("text %q", text)
	}
}

type tarFile struct {
	name    string
	content string
}

// runScript runs a remote script through bash the way the fake remote does and returns stdout, stderr and the exit code.
func runScript(t *testing.T, script string, stdin []byte) (string, string, int) {
	t.Helper()
	bash, err := FindBash()
	if err != nil {
		t.Skip(err)
	}
	var out, errb bytes.Buffer
	err = runCmd(context.Background(), bash, []string{"-c", script}, bytes.NewReader(stdin), &out, &errb, "fake remote")
	if err == nil {
		return out.String(), errb.String(), 0
	}
	var te *Error
	if !errors.As(err, &te) {
		t.Fatal(err)
	}
	return out.String(), errb.String(), te.ExitCode
}

func tarOf(t *testing.T, files []tarFile, mtime int64) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, f := range files {
		hdr := &tar.Header{Typeflag: tar.TypeReg, Name: f.name, Size: int64(len(f.content)), Mode: 0o644, ModTime: time.Unix(mtime, 0)}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(f.content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func upRequest(t *testing.T, files []tarFile, mtime int64) []byte {
	t.Helper()
	var recs []UpRecord
	for _, f := range files {
		recs = append(recs, UpRecord{Type: 'f', Size: int64(len(f.content)), Mtime: mtime, Path: f.name})
	}
	var buf bytes.Buffer
	if err := WriteUpHeader(&buf, recs); err != nil {
		t.Fatal(err)
	}
	buf.Write(tarOf(t, files, mtime))
	return buf.Bytes()
}

func parseRecords(s string) []Record {
	var recs []Record
	w := &RecordWriter{OnRecord: func(r Record) { recs = append(recs, r) }}
	w.Write([]byte(s))
	w.Flush()
	return recs
}

func kindCount(recs []Record, kind string) int {
	n := 0
	for _, r := range recs {
		if r.Kind == kind {
			n++
		}
	}
	return n
}

// noPwned fails when a command injected through a file name left a pwned* file in one of dirs.
func noPwned(t *testing.T, dirs ...string) {
	t.Helper()
	for _, d := range dirs {
		if m, _ := filepath.Glob(filepath.Join(d, "pwned*")); len(m) > 0 {
			t.Errorf("command injection left %v in %s", m, d)
		}
	}
}

// sandboxEnv points HOME and TMPDIR at fresh folders, so anything a script writes there is visible to noPwned.
func sandboxEnv(t *testing.T) (home, tmp string) {
	t.Helper()
	home, tmp = t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("TMPDIR", tmp)
	return home, tmp
}

var injectionNames = []tarFile{
	{"$(touch pwned)", "one"},
	{"`touch pwned2`.txt", "two"},
	{"a[$(touch pwned3)].txt", "three"},
	{"$((1+1)).txt", "four"},
}

func TestUpScriptInjectionNamesAreInert(t *testing.T) {
	home, tmp := sandboxEnv(t)
	root := filepath.Join(t.TempDir(), "root")
	for round, suffix := range []string{"", "again"} {
		files := make([]tarFile, len(injectionNames))
		for i, f := range injectionNames {
			files[i] = tarFile{f.name, f.content + suffix}
		}
		stdout, stderr, code := runScript(t, UpScript(root, "644", "755"), upRequest(t, files, 1700000000))
		recs := parseRecords(stderr)
		if code != 0 || kindCount(recs, "OK") != len(files) || kindCount(recs, "FAIL") != 0 {
			t.Fatalf("round %d: exit %d, records %#v, stdout %q, stderr %q", round, code, recs, stdout, stderr)
		}
		for _, f := range files {
			data, err := os.ReadFile(filepath.Join(root, f.name))
			if err != nil || string(data) != f.content {
				t.Errorf("round %d: %s: %q, %v", round, f.name, data, err)
			}
		}
	}
	noPwned(t, ".", root, filepath.Dir(root), tmp, home)
}

func TestUpScriptNonDigitNumbersExitFourAndCreateNothing(t *testing.T) {
	home, tmp := sandboxEnv(t)
	cases := map[string]string{
		"size with command":  "1\nf\t1;touch pwned4\t1700000000\tx.txt\x00",
		"mtime with command": "1\nf\t3\ta[$(touch pwned5)]\tx.txt\x00",
		"empty mtime":        "1\nf\t3\t\tx.txt\x00",
		"empty size":         "1\nf\t\t1700000000\tx.txt\x00",
	}
	for name, req := range cases {
		root := filepath.Join(t.TempDir(), "root")
		stdout, stderr, code := runScript(t, UpScript(root, "644", "755"), []byte(req+"abc"))
		if code != 4 {
			t.Errorf("%s: exit %d, want 4 (stdout %q, stderr %q)", name, code, stdout, stderr)
		}
		if kindCount(parseRecords(stderr), "END") != 0 {
			t.Errorf("%s: END record after a refused request", name)
		}
		if _, err := os.Stat(root); err == nil {
			t.Errorf("%s: the root folder was created", name)
		}
	}
	noPwned(t, ".", tmp, home)
}

func TestUpScriptEndOnlyOnSuccess(t *testing.T) {
	sandboxEnv(t)
	base := t.TempDir()
	ok := upRequest(t, []tarFile{{"a.txt", "a"}}, 1700000000)

	_, stderr, code := runScript(t, UpScript(filepath.Join(base, "ok"), "644", "755"), ok)
	if code != 0 || kindCount(parseRecords(stderr), "END") != 1 {
		t.Errorf("success: exit %d, stderr %q", code, stderr)
	}

	blocker := filepath.Join(base, "file")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, stderr, code = runScript(t, UpScript(blocker, "644", "755"), ok)
	recs := parseRecords(stderr)
	if code != 3 || kindCount(recs, "ROOT") != 1 || kindCount(recs, "END") != 0 {
		t.Errorf("root unusable: exit %d, records %#v", code, recs)
	}

	_, stderr, code = runScript(t, UpScript(filepath.Join(base, "bad"), "644", "755"), []byte("nope\n"))
	if code != 4 || kindCount(parseRecords(stderr), "END") != 0 {
		t.Errorf("bad header: exit %d, stderr %q", code, stderr)
	}
}

func TestUpScriptCutRequestHasNoEnd(t *testing.T) {
	sandboxEnv(t)
	root := filepath.Join(t.TempDir(), "root")
	req := []byte("2\nf\t3\t1700000000\ta.txt\x00")
	req = append(req, tarOf(t, []tarFile{{"a.txt", "abc"}}, 1700000000)...)
	_, stderr, code := runScript(t, UpScript(root, "644", "755"), req)
	if code != 4 || kindCount(parseRecords(stderr), "END") != 0 {
		t.Errorf("cut request: exit %d, stderr %q", code, stderr)
	}
}

func TestUpScriptRefusesFileBelowLinkedFolder(t *testing.T) {
	home, tmp := sandboxEnv(t)
	base := t.TempDir()
	root := filepath.Join(base, "root")
	outside := filepath.Join(base, "outside")
	for _, d := range []string{root, outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(root, "app")); err != nil {
		t.Skipf("cannot create a symlink here: %v", err)
	}
	recs := []UpRecord{{Type: 'd', Path: "app/sub"}, {Type: 'f', Size: 1, Mtime: 1700000000, Path: "app/x.txt"}, {Type: 'f', Size: 2, Mtime: 1700000000, Path: "ok.txt"}}
	var buf bytes.Buffer
	if err := WriteUpHeader(&buf, recs); err != nil {
		t.Fatal(err)
	}
	buf.Write(tarOf(t, []tarFile{{"app/x.txt", "x"}, {"ok.txt", "ok"}}, 1700000000))
	_, stderr, code := runScript(t, UpScript(root, "644", "755"), buf.Bytes())
	got := parseRecords(stderr)
	if code != 0 || kindCount(got, "END") != 1 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	if kindCount(got, "FAIL") != 2 || kindCount(got, "OK") != 1 {
		t.Errorf("records %#v", got)
	}
	if _, err := os.Stat(filepath.Join(outside, "x.txt")); err == nil {
		t.Errorf("file was written through the link")
	}
	if _, err := os.Stat(filepath.Join(outside, "sub")); err == nil {
		t.Errorf("folder was made through the link")
	}
	noPwned(t, ".", tmp, home)
}

func TestDownScriptOddNamesAndEnd(t *testing.T) {
	home, tmp := sandboxEnv(t)
	root := t.TempDir()
	names := []string{"-dash.txt", "--help", "$(touch pwned6).txt", "`touch pwned7`.txt", "a[$(touch pwned8)].txt"}
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(root, n), []byte("data:"+n), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var req bytes.Buffer
	if err := WriteDownHeader(&req, names); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := runScript(t, DownScript(root), req.Bytes())
	if code != 0 || kindCount(parseRecords(stderr), "END") != 1 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	tr := tar.NewReader(strings.NewReader(stdout))
	got := map[string]string{}
	for {
		h, err := tr.Next()
		if err != nil {
			break
		}
		data, _ := io.ReadAll(tr)
		got[h.Name] = string(data)
	}
	for _, n := range names {
		if got[n] != "data:"+n {
			t.Errorf("%s: %q", n, got[n])
		}
	}
	noPwned(t, ".", root, tmp, home)
}

func TestDownScriptHardLinkedPairArrivesAsTwoFiles(t *testing.T) {
	sandboxEnv(t)
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "one.txt"), []byte("same"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(root, "one.txt"), filepath.Join(root, "two.txt")); err != nil {
		t.Skipf("cannot create a hard link here: %v", err)
	}
	names := []string{"one.txt", "two.txt"}
	var req bytes.Buffer
	if err := WriteDownHeader(&req, names); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := runScript(t, DownScript(root), req.Bytes())
	if code != 0 || kindCount(parseRecords(stderr), "END") != 1 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	tr := tar.NewReader(strings.NewReader(stdout))
	got := map[string]string{}
	for {
		h, err := tr.Next()
		if err != nil {
			break
		}
		data, _ := io.ReadAll(tr)
		if h.Typeflag != tar.TypeReg {
			t.Errorf("%s: type %q, want a regular file entry", h.Name, h.Typeflag)
		}
		got[h.Name] = string(data)
	}
	for _, n := range names {
		if got[n] != "same" {
			t.Errorf("%s: %q, want both names with their content", n, got[n])
		}
	}
}

func TestDownScriptNoEndOnRootError(t *testing.T) {
	sandboxEnv(t)
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	var req bytes.Buffer
	if err := WriteDownHeader(&req, []string{"a.txt"}); err != nil {
		t.Fatal(err)
	}
	_, stderr, code := runScript(t, DownScript(blocker), req.Bytes())
	recs := parseRecords(stderr)
	if code != 3 || kindCount(recs, "ROOT") != 1 || kindCount(recs, "END") != 0 {
		t.Errorf("exit %d, records %#v", code, recs)
	}
}

func TestDownScriptBadHeaderHasNoEnd(t *testing.T) {
	sandboxEnv(t)
	_, stderr, code := runScript(t, DownScript(t.TempDir()), []byte("x\n"))
	if code != 4 || kindCount(parseRecords(stderr), "END") != 0 {
		t.Errorf("exit %d, stderr %q", code, stderr)
	}
}

func TestRunCmdKeepsExitCode(t *testing.T) {
	bash, err := FindBash()
	if err != nil {
		t.Skip(err)
	}
	err = runCmd(context.Background(), bash, []string{"-c", "exit 7"}, nil, nil, nil, "test")
	var te *Error
	if !errors.As(err, &te) || te.ExitCode != 7 {
		t.Errorf("exit 7 gave %v", err)
	}
	err = runCmd(context.Background(), filepath.Join(t.TempDir(), "no-such-program"), nil, nil, nil, nil, "test")
	if !errors.As(err, &te) || te.ExitCode != -1 {
		t.Errorf("missing program gave %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err = runCmd(ctx, bash, []string{"-c", "sleep 5"}, nil, nil, nil, "test")
	if !errors.As(err, &te) || te.ExitCode != -1 {
		t.Errorf("cancelled command gave %v", err)
	}
}

func TestRecordWriterNewlineInPathAndNoteAndEnd(t *testing.T) {
	var recs []Record
	w := &RecordWriter{OnRecord: func(r Record) { recs = append(recs, r) }}
	w.Write([]byte("\x00@sftpx\tNOTE\tf\towner\tdir/a\nb.txt\x00@sftpx\tEND\t2\x00"))
	want := []Record{
		{Kind: "NOTE", Fields: []string{"f", "owner", "dir/a\nb.txt"}},
		{Kind: "END", Fields: []string{"2"}},
	}
	if !reflect.DeepEqual(recs, want) {
		t.Errorf("records %#v", recs)
	}
}

func TestPlainTextSkipsRecords(t *testing.T) {
	if got := plainText("warn\x00@sftpx\tEND\x00boom"); got != "warn\nboom" {
		t.Errorf("plainText = %q", got)
	}
}
