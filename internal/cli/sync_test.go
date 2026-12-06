package cli

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"sftpx/internal/xfer"
)

func enterProject(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".sftpx"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".sftpx", "config.json"), []byte(`{"host":"srv","remotePath":"/srv/project"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chdir(old) })
}

func TestParseArgsAcceptsFlagsAnywhere(t *testing.T) {
	names := []string{"n", "y", "f", "all", "delete", "json"}
	fs := newFlags("up")
	for _, name := range names {
		fs.Bool(name, false, "")
	}
	pos, err := parseArgs(fs, []string{"a", "-n", "b", "--json", "-y", "c", "-f", "--all", "--delete"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"a", "b", "c"}; !reflect.DeepEqual(pos, want) {
		t.Errorf("paths %v, want %v", pos, want)
	}
	for _, name := range names {
		if fs.Lookup(name).Value.String() != "true" {
			t.Errorf("-%s was not set", name)
		}
	}
}

func TestSyncRefusalsWithoutTerminal(t *testing.T) {
	enterProject(t)
	cmds := map[string]func(*env, []string) (int, error){"up": (*env).cmdUp, "down": (*env).cmdDown}
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"--all", "--delete"}, "--all and --delete cannot be combined"},
		{[]string{"-f"}, "refused without a terminal: -f need -y too"},
		{[]string{"--all"}, "refused without a terminal: --all need -y too"},
		{[]string{"--delete"}, "refused without a terminal: --delete need -y too"},
		{[]string{"-f", "--delete"}, "refused without a terminal: -f, --delete need -y too"},
	}
	for name, cmd := range cmds {
		for _, c := range cases {
			var out, errb bytes.Buffer
			e := &env{stdin: strings.NewReader(""), stdout: &out, stderr: &errb}
			code, err := cmd(e, c.args)
			if code != 2 || err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%s %v: code %d, err %v, want exit 2 with %q", name, c.args, code, err, c.want)
			}
			if out.Len() != 0 {
				t.Errorf("%s %v: stdout %q, want nothing sent or printed", name, c.args, out.String())
			}
		}
	}
}

func TestSyncQuestionTexts(t *testing.T) {
	const remote = "srv:/srv/project"
	items := []xfer.Item{{Path: "a", Size: 1000}, {Path: "b", Size: 2000}, {Path: "c", Size: 3000}}
	deletes := []xfer.Item{{Path: "x", Size: 1}, {Path: "y", Size: 1}}
	size := humanSize(6000)
	cases := []struct {
		name string
		plan xfer.Plan
		dir  xfer.Direction
		all  bool
		want string
	}{
		{"upload", xfer.Plan{Send: items}, xfer.Up, false,
			"send 3 file(s), " + size + " to " + remote + "? [y/N] "},
		{"upload with deletes", xfer.Plan{Send: items, Delete: deletes}, xfer.Up, false,
			"send 3 file(s), " + size + " and DELETE 2 file(s) on " + remote + "? [y/N] "},
		{"upload overwrite", xfer.Plan{Send: items}, xfer.Up, true,
			"OVERWRITE everything: send 3 file(s), " + size + " to " + remote + "; files that are newer there will be replaced. Continue? [y/N] "},
		{"download", xfer.Plan{Send: items}, xfer.Down, false,
			"get 3 file(s), " + size + " from " + remote + "? [y/N] "},
		{"download with deletes", xfer.Plan{Send: items, Delete: deletes}, xfer.Down, false,
			"get 3 file(s), " + size + " and DELETE 2 local file(s)? [y/N] "},
		{"download overwrite", xfer.Plan{Send: items}, xfer.Down, true,
			"OVERWRITE everything: get 3 file(s), " + size + " from " + remote + "; local files that are newer will be replaced. Continue? [y/N] "},
	}
	for _, c := range cases {
		if got := question(c.plan, remote, c.dir, c.all); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}

func TestReadYesAnswers(t *testing.T) {
	cases := map[string]bool{
		"y\n": true, "Y\n": true, "yes\n": true, "YES\n": true, "  yes \n": true,
		"\n": false, "n\n": false, "no\n": false, "yess\n": false, "": false,
	}
	for in, want := range cases {
		if got := readYes(bufio.NewReader(strings.NewReader(in))); got != want {
			t.Errorf("answer %q: got %v, want %v", in, got, want)
		}
	}
}

func TestTimeText(t *testing.T) {
	cases := map[time.Duration]string{
		0:                      "<1 s",
		999 * time.Millisecond: "<1 s",
		2 * time.Second:        "2 s",
		65 * time.Second:       "1 min 5 s",
	}
	for d, want := range cases {
		if got := formatDuration(d); got != want {
			t.Errorf("%v: got %q, want %q", d, got, want)
		}
	}
}

func TestLostWordingFollowsExitCode(t *testing.T) {
	cases := []struct {
		res  xfer.Result
		want string
	}{
		{xfer.Result{ExitCode: 255}, "connection lost after 1 of 3 file(s) were confirmed by the server"},
		{xfer.Result{ExitCode: -1}, "connection lost after 1 of 3 file(s)"},
		{xfer.Result{ExitCode: 0, ServerText: []string{"tar: boom"}}, "the server script ended early: tar: boom after 1 of 3 file(s)"},
		{xfer.Result{ExitCode: 4, ServerText: []string{"bad request"}}, "the server script rejected the request: bad request after 1 of 3 file(s)"},
	}
	for _, c := range cases {
		err := lostError(c.res, 1, 3, xfer.Up, "srv:/srv/project")
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("exit %d: %v, want %q", c.res.ExitCode, err, c.want)
		}
	}
}

func TestFailureSummaryCountsWarnedPaths(t *testing.T) {
	var out, errb bytes.Buffer
	e := &env{stdin: strings.NewReader(""), stdout: &out, stderr: &errb}
	run := &syncRun{dir: xfer.Down, plan: xfer.Plan{
		Send: []xfer.Item{{Path: "a.txt", Size: 3}},
		Warn: []xfer.Warning{{Path: "A.txt", Kind: "case clash", Text: "case clash: A.txt and a.txt (Windows treats them as one file)"}},
	}}
	res := xfer.Result{
		Sent:   []xfer.Done{{Path: "a.txt", Size: 3}},
		Failed: []xfer.Failure{{Path: "A.txt", Kind: "case-clash", Line: "! case clash: A.txt and a.txt (Windows treats them as one file)"}},
	}
	code, err := e.finishSync(run, res, "srv:/srv/project")
	if code != 1 || err == nil {
		t.Fatalf("code %d, err %v", code, err)
	}
	want := fmt.Sprintf("failed: download 1 of 2 file(s) arrived (%s); 1 did not:", humanSize(3))
	if !strings.Contains(errb.String(), want) {
		t.Errorf("stderr %q, want it to contain %q", errb.String(), want)
	}
	if !strings.HasPrefix(err.Error(), "1 file(s) failed;") {
		t.Errorf("error %q, want it to start with %q", err, "1 file(s) failed;")
	}
}

func TestFailureSummaryCountsADeleteAsOtherProblem(t *testing.T) {
	var out, errb bytes.Buffer
	e := &env{stdin: strings.NewReader(""), stdout: &out, stderr: &errb}
	run := &syncRun{dir: xfer.Down, plan: xfer.Plan{
		Send:   []xfer.Item{{Path: "a.txt", Size: 3}},
		Delete: []xfer.Item{{Path: "old.txt", Size: 1}},
	}}
	res := xfer.Result{
		Sent:   []xfer.Done{{Path: "a.txt", Size: 3}},
		Failed: []xfer.Failure{{Path: "old.txt", Kind: "local", Line: "! LOCAL old.txt  cannot delete: access denied"}},
	}
	if code, err := e.finishSync(run, res, "srv:/srv/project"); code != 1 || err == nil {
		t.Fatalf("code %d, err %v", code, err)
	}
	want := fmt.Sprintf("failed: download 1 of 1 file(s) arrived (%s); 1 other problem(s):\n  old.txt   cannot delete: access denied\n", humanSize(3))
	if errb.String() != want {
		t.Errorf("stderr\n %q\nwant\n %q", errb.String(), want)
	}
}

func TestInterruptedCountsOnlyFilesToSend(t *testing.T) {
	var out, errb bytes.Buffer
	e := &env{stdin: strings.NewReader(""), stdout: &out, stderr: &errb}
	run := &syncRun{dir: xfer.Up, plan: xfer.Plan{
		Send: []xfer.Item{{Path: "a.txt", Size: 1}, {Path: "b.txt", Size: 1}},
		Warn: []xfer.Warning{{Path: "CON", Kind: "invalid name", Text: "invalid name: CON (Windows cannot hold this name)"}},
	}}
	res := xfer.Result{Interrupted: true, Sent: []xfer.Done{{Path: "a.txt", Size: 1}, {Path: "b.txt", Size: 1}}}
	code, err := e.finishSync(run, res, "srv:/srv/project")
	if code != 1 || err == nil || err.Error() != "interrupted: 2 of 2 file(s) were confirmed before the stop" {
		t.Errorf("code %d, err %v", code, err)
	}
}

func TestLostCountsOnlyFilesToSend(t *testing.T) {
	var out, errb bytes.Buffer
	e := &env{stdin: strings.NewReader(""), stdout: &out, stderr: &errb}
	run := &syncRun{dir: xfer.Up, plan: xfer.Plan{
		Send: []xfer.Item{{Path: "a.txt", Size: 1}, {Path: "b.txt", Size: 1}, {Path: "c.txt", Size: 1}},
		Warn: []xfer.Warning{{Path: "CON", Kind: "invalid name", Text: "invalid name: CON (Windows cannot hold this name)"}, {Path: "d/CON", Kind: "invalid name", Text: "invalid name: d/CON (Windows cannot hold this name)"}},
	}}
	res := xfer.Result{Lost: true, ExitCode: -1, Sent: []xfer.Done{{Path: "a.txt", Size: 1}}}
	code, err := e.finishSync(run, res, "srv:/srv/project")
	if code != 1 || err == nil || !strings.Contains(err.Error(), "connection lost after 1 of 3 file(s)") {
		t.Errorf("code %d, err %v", code, err)
	}
}

func TestFailureListShowsPathOnce(t *testing.T) {
	cases := []struct {
		f    xfer.Failure
		want string
	}{
		{xfer.Failure{Path: "two.txt", Line: "! FAILED two.txt  not in the stream from the server"}, "not in the stream from the server"},
		{xfer.Failure{Path: "c/a.php", Line: "! PERMISSION c/a.php  owner root:root  fix: x"}, "not writable on the server, owner root:root  fix: x"},
		{xfer.Failure{Path: "A.txt", Line: "! case clash: A.txt and a.txt"}, "case clash: A.txt and a.txt"},
		{xfer.Failure{Path: "a/CON", Line: "! invalid name: a/CON (Windows cannot hold this name)"}, "invalid name (Windows cannot hold this name)"},
		{xfer.Failure{Path: "a/b", Line: "! link in path: a/b (a is a link on the server; not sent)"}, "link in path (a is a link on the server; not sent)"},
		{xfer.Failure{Path: "CON", Line: "! invalid name: CONX (Windows cannot hold this name)"}, "invalid name: CONX (Windows cannot hold this name)"},
	}
	for _, c := range cases {
		if got := failReason(c.f); got != c.want {
			t.Errorf("failReason(%q) = %q, want %q", c.f.Line, got, c.want)
		}
	}
}
