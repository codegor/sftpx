package xfer

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sftpx/internal/transport"
)

const testMtime = 1700000000

type stubRemote struct {
	run func(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer) error
}

func (s *stubRemote) Run(ctx context.Context, _ string, stdin io.Reader, stdout, stderr io.Writer) error {
	return s.run(ctx, stdin, stdout, stderr)
}

func (s *stubRemote) Describe() string { return "srv:/srv/project" }
func (s *stubRemote) Path() string     { return "/srv/project" }
func (s *stubRemote) SSHPath() string  { return "" }

func rec(kind string, fields ...string) string {
	return "\x00@sftpx\t" + kind + "\t" + strings.Join(fields, "\t") + "\x00"
}

// upStub reads the whole request, then writes stderr text and returns err.
func upStub(stderr string, err error) *stubRemote {
	return &stubRemote{run: func(_ context.Context, stdin io.Reader, _, errw io.Writer) error {
		io.Copy(io.Discard, stdin)
		io.WriteString(errw, stderr)
		return err
	}}
}

// downStub writes the tar bytes to stdout, then stderr text, and returns err.
func downStub(tarData []byte, stderr string, err error) *stubRemote {
	return &stubRemote{run: func(_ context.Context, _ io.Reader, out, errw io.Writer) error {
		if len(tarData) > 0 {
			out.Write(tarData)
		}
		io.WriteString(errw, stderr)
		return err
	}}
}

type tarMember struct{ name, body string }

func tarOf(t *testing.T, members ...tarMember) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, m := range members {
		hdr := &tar.Header{Typeflag: tar.TypeReg, Name: m.name, Size: int64(len(m.body)), Mode: 0o644, ModTime: time.Unix(testMtime, 0)}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(m.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func oneFileUpload(t *testing.T) (string, Plan) {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("abc"), 0o644); err != nil {
		t.Fatal(err)
	}
	return root, Plan{Dir: Up, User: "alex", FileMode: "644", DirMode: "755", Mode: "compare",
		Send: []Item{{Path: "a.txt", Size: 3, Mtime: testMtime}}}
}

func downPlan(members ...tarMember) Plan {
	p := Plan{Dir: Down, GOOS: "linux", Mode: "compare"}
	for _, m := range members {
		p.Send = append(p.Send, Item{Path: m.name, Size: int64(len(m.body)), Mtime: testMtime})
	}
	return p
}

func TestUploadEndRecordMeansFinished(t *testing.T) {
	root, p := oneFileUpload(t)
	stderr := rec("OK", "3", "1700000000", "a.txt") + rec("END", "1")
	res, err := Upload(context.Background(), upStub(stderr, nil), root, p, Hooks{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Lost || res.Interrupted || len(res.Sent) != 1 || len(res.Failed) != 0 {
		t.Fatalf("result %+v", res)
	}
}

func TestUploadWithoutEndIsLost(t *testing.T) {
	cases := []struct {
		name     string
		stderr   string
		err      error
		exit     int
		wantText string
	}{
		{"connection lost", "", &transport.Error{What: "ssh", Detail: "broken pipe", ExitCode: 255}, 255, ""},
		{"ended early", "", nil, 0, ""},
		{"script rejected", "bad request\n", &transport.Error{What: "ssh", Detail: "bad request", ExitCode: 4}, 4, "bad request"},
	}
	for _, c := range cases {
		root, p := oneFileUpload(t)
		res, err := Upload(context.Background(), upStub(c.stderr, c.err), root, p, Hooks{})
		if err != nil {
			t.Fatal(err)
		}
		if !res.Lost || res.ExitCode != c.exit {
			t.Errorf("%s: lost %v, exit %d, want lost and exit %d", c.name, res.Lost, res.ExitCode, c.exit)
		}
		if c.wantText != "" && (len(res.ServerText) != 1 || res.ServerText[0] != c.wantText) {
			t.Errorf("%s: server text %q, want %q", c.name, res.ServerText, c.wantText)
		}
	}
}

func TestUploadNoteWithOKIsSentNotFailed(t *testing.T) {
	root, p := oneFileUpload(t)
	stderr := rec("NOTE", "mtime", "www-data:www-data", "a.txt") + rec("OK", "3", "1700000000", "a.txt") + rec("END", "1")
	res, err := Upload(context.Background(), upStub(stderr, nil), root, p, Hooks{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Lost || len(res.Sent) != 1 || len(res.Notes) != 1 || len(res.Failed) != 0 {
		t.Fatalf("result %+v", res)
	}
	if n := res.Notes[0]; n.Path != "a.txt" || n.What != "mtime" || n.Owner != "www-data:www-data" {
		t.Errorf("note %+v", n)
	}
}

func TestUploadRootRecordIsNotLost(t *testing.T) {
	root, p := oneFileUpload(t)
	stderr := rec("ROOT", "/srv/project")
	res, err := Upload(context.Background(), upStub(stderr, &transport.Error{What: "ssh", Detail: "exit 3", ExitCode: 3}), root, p, Hooks{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Lost || !res.RootGone {
		t.Errorf("lost %v, root gone %v", res.Lost, res.RootGone)
	}
}

func TestUploadPermissionRecordGivesFixHint(t *testing.T) {
	root, p := oneFileUpload(t)
	stderr := rec("PERM", "root:root", "config", "config/app.php") + rec("OK", "3", "1700000000", "a.txt") + rec("END", "1")
	res, err := Upload(context.Background(), upStub(stderr, nil), root, p, Hooks{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Failed) != 1 || res.Failed[0].Path != "config/app.php" || res.Failed[0].Kind != "permission" {
		t.Fatalf("failed %+v", res.Failed)
	}
	if !strings.Contains(res.Failed[0].Line, `sudo chown alex /srv/project/config"`) {
		t.Errorf("fix hint: %q", res.Failed[0].Line)
	}
	if res.Lost || len(res.Sent) != 1 {
		t.Errorf("the other file must still arrive: %+v", res)
	}
}

func TestUploadPermissionOwnedByUserSaysChmod(t *testing.T) {
	root, p := oneFileUpload(t)
	stderr := rec("PERM", "alex:alex", "config", "config/app.php") + rec("END", "0")
	res, err := Upload(context.Background(), upStub(stderr, nil), root, p, Hooks{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Failed) != 1 {
		t.Fatalf("failed %+v", res.Failed)
	}
	if !strings.Contains(res.Failed[0].Line, `chmod u+w /srv/project/config"`) || strings.Contains(res.Failed[0].Line, "sudo") {
		t.Errorf("fix hint: %q", res.Failed[0].Line)
	}
}

func TestDownloadEndAndWholeStreamIsDone(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "old.txt"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	members := []tarMember{{"a.txt", "abc"}, {"dir/b.txt", "de"}}
	p := downPlan(members...)
	p.Delete = []Item{{Path: "old.txt", Size: 3, Mtime: testMtime, Reason: "only on this side"}}
	res, err := Download(context.Background(), downStub(tarOf(t, members...), rec("END", "2"), nil), root, p, Hooks{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Lost || len(res.Sent) != 2 || len(res.Failed) != 0 {
		t.Fatalf("result %+v", res)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "dir", "b.txt")); string(data) != "de" {
		t.Errorf("dir/b.txt: %q", data)
	}
	if len(res.Deleted) != 1 || res.Deleted[0] != "old.txt" {
		t.Errorf("deleted %v", res.Deleted)
	}
	if _, err := os.Stat(filepath.Join(root, "old.txt")); err == nil {
		t.Errorf("old.txt was not deleted")
	}
}

func TestDownloadStreamCutBetweenMembersIsLostEvenWithEnd(t *testing.T) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "a.txt", Size: 3, Mode: 0o644}); err != nil {
		t.Fatal(err)
	}
	tw.Write([]byte("abc"))
	tw.Flush()
	root := t.TempDir()
	p := downPlan(tarMember{"a.txt", "abc"}, tarMember{"b.txt", "de"})
	res, err := Download(context.Background(), downStub(buf.Bytes(), rec("END", "2"), nil), root, p, Hooks{})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Lost {
		t.Errorf("a stream cut between members was not lost: %+v", res)
	}
}

func TestDownloadStreamCutInsideMemberLeavesNoPartFile(t *testing.T) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "a.txt", Size: 10, Mode: 0o644}); err != nil {
		t.Fatal(err)
	}
	tw.Write([]byte("abc"))
	root := t.TempDir()
	res, err := Download(context.Background(), downStub(buf.Bytes(), rec("END", "1"), nil), root, downPlan(tarMember{"a.txt", "0123456789"}), Hooks{})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Lost {
		t.Errorf("a cut member was not lost: %+v", res)
	}
	for _, name := range []string{"a.txt", ".a.txt.sftpx-part"} {
		if _, err := os.Stat(filepath.Join(root, name)); err == nil {
			t.Errorf("%s is left behind", name)
		}
	}
}

func TestDownloadRootRecordIsNotLostAndDeletesNothing(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "old.txt"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := downPlan(tarMember{"a.txt", "abc"})
	p.Delete = []Item{{Path: "old.txt", Size: 3, Mtime: testMtime, Reason: "only on this side"}}
	stderr := rec("ROOT", "/srv/project")
	res, err := Download(context.Background(), downStub(nil, stderr, &transport.Error{What: "ssh", Detail: "exit 3", ExitCode: 3}), root, p, Hooks{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Lost || !res.RootGone {
		t.Errorf("lost %v, root gone %v", res.Lost, res.RootGone)
	}
	if _, err := os.Stat(filepath.Join(root, "old.txt")); err != nil {
		t.Errorf("old.txt was deleted after a ROOT record: %v", err)
	}
}

func TestDownloadPlainTextExitFourIsLost(t *testing.T) {
	root := t.TempDir()
	res, err := Download(context.Background(), downStub(nil, "bad request in the request\n", &transport.Error{What: "ssh", Detail: "x", ExitCode: 4}), root, downPlan(tarMember{"a.txt", "abc"}), Hooks{})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Lost || res.ExitCode != 4 || len(res.ServerText) != 1 || res.ServerText[0] != "bad request in the request" {
		t.Errorf("result %+v", res)
	}
}

func TestDownloadPlannedFileMissingFromStreamFails(t *testing.T) {
	root := t.TempDir()
	a, b := tarMember{"a.txt", "abc"}, tarMember{"b.txt", "de"}
	res, err := Download(context.Background(), downStub(tarOf(t, a), rec("END", "2"), nil), root, downPlan(a, b), Hooks{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Lost || len(res.Sent) != 1 {
		t.Fatalf("result %+v", res)
	}
	if len(res.Failed) != 1 || res.Failed[0].Path != "b.txt" || res.Failed[0].Detail != "not in the stream" {
		t.Errorf("failed %+v, want b.txt not in the stream", res.Failed)
	}
}

func TestDownloadCancelledIsInterruptedAndRemovesPartFile(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "a.txt", Size: 10, Mode: 0o644}); err != nil {
		t.Fatal(err)
	}
	tw.Write([]byte("abc"))
	stub := &stubRemote{run: func(c context.Context, _ io.Reader, out, _ io.Writer) error {
		out.Write(buf.Bytes())
		cancel()
		return c.Err()
	}}
	root := t.TempDir()
	res, err := Download(ctx, stub, root, downPlan(tarMember{"a.txt", "0123456789"}), Hooks{})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Interrupted {
		t.Errorf("not interrupted: %+v", res)
	}
	for _, name := range []string{"a.txt", ".a.txt.sftpx-part"} {
		if _, err := os.Stat(filepath.Join(root, name)); err == nil {
			t.Errorf("%s is left behind", name)
		}
	}
}

func TestUploadCancelledIsInterrupted(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	root, p := oneFileUpload(t)
	stub := &stubRemote{run: func(c context.Context, stdin io.Reader, _, _ io.Writer) error {
		stdin.Read(make([]byte, 16))
		cancel()
		return c.Err()
	}}
	res, err := Upload(ctx, stub, root, p, Hooks{})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Interrupted || len(res.Sent) != 0 {
		t.Errorf("result %+v, want interrupted with nothing sent", res)
	}
}

func TestHintQuote(t *testing.T) {
	cases := map[string]string{
		"/var/www/app.php": "/var/www/app.php",
		"a b":              `'a b'`,
		"it's":             `'it'\\''s'`,
		`q"d`:              `'q\"d'`,
		"$x":               `'\$x'`,
		"x`y":              "'x\\`y'",
	}
	for in, want := range cases {
		if got := hintQuote(in); got != want {
			t.Errorf("hintQuote(%q) = %q, want %q", in, got, want)
		}
	}
}
