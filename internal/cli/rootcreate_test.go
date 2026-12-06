package cli

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
)

type stubRemote struct {
	scripts []string
	fail    error
}

func (s *stubRemote) Run(_ context.Context, script string, _ io.Reader, _, _ io.Writer) error {
	s.scripts = append(s.scripts, script)
	return s.fail
}

func (s *stubRemote) Describe() string { return "srv:/srv/app" }
func (s *stubRemote) Path() string     { return "/srv/app" }
func (s *stubRemote) SSHPath() string  { return "" }

func TestMakeMissingRoot(t *testing.T) {
	cases := []struct {
		name       string
		in         string
		yes, tty   bool
		asJSON     bool
		fail       error
		wantRun    bool
		wantErr    string
		wantOut    string
		wantErrOut string
	}{
		{name: "yes creates", yes: true, wantRun: true, wantOut: "created srv:/srv/app\n"},
		{name: "terminal yes", in: "y\n", tty: true, wantRun: true, wantOut: "created srv:/srv/app\n", wantErrOut: "Remote folder srv:/srv/app does not exist. Create it? [y/N] "},
		{name: "terminal no", in: "n\n", tty: true, wantErr: "nothing was created"},
		{name: "terminal default is no", in: "\n", tty: true, wantErr: "nothing was created"},
		{name: "no terminal without yes never asks", wantErr: "or run again with -y to create it"},
		{name: "json keeps stdout clean", yes: true, asJSON: true, wantRun: true, wantErrOut: "created srv:/srv/app\n"},
		{name: "mkdir failure names the path", yes: true, fail: errors.New("Permission denied"), wantRun: true, wantErr: "cannot create the remote folder srv:/srv/app: Permission denied"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var out, errb bytes.Buffer
			e := &env{stdin: strings.NewReader(c.in), stdout: &out, stderr: &errb}
			rem := &stubRemote{fail: c.fail}
			err := e.makeMissingRoot(context.Background(), rem, "cfg.json", bufio.NewReader(strings.NewReader(c.in)), c.yes, c.tty, c.asJSON)
			if c.wantErr == "" && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr)) {
				t.Fatalf("error %v, want it to contain %q", err, c.wantErr)
			}
			if c.wantRun != (len(rem.scripts) == 1) {
				t.Fatalf("scripts run: %v, want run %v", rem.scripts, c.wantRun)
			}
			if c.wantRun && !strings.HasPrefix(rem.scripts[0], "mkdir -p -m 755 -- ") {
				t.Errorf("script %q", rem.scripts[0])
			}
			if out.String() != c.wantOut {
				t.Errorf("stdout %q, want %q", out.String(), c.wantOut)
			}
			if !strings.Contains(errb.String(), c.wantErrOut) {
				t.Errorf("stderr %q, want it to contain %q", errb.String(), c.wantErrOut)
			}
			if c.fail != nil && !strings.Contains(err.Error(), `check "remotePath" in cfg.json`) {
				t.Errorf("mkdir failure has no config hint: %v", err)
			}
		})
	}
}
