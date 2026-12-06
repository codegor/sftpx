package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sftpx/internal/traymodel"
)

func TestTrayAgentInstallStates(t *testing.T) {
	home := t.TempDir()
	path := traymodel.AgentPath(home)
	state, bak, err := trayAgentInstall(home, "/Users/alex/bin/sftpx")
	if err != nil || state != "installed" || bak != "" {
		t.Fatalf("first install: %q %q %v", state, bak, err)
	}
	b, _ := os.ReadFile(path)
	if !bytes.Equal(b, traymodel.AgentPlist("/Users/alex/bin/sftpx")) {
		t.Fatal("the file is not the agent plist")
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o644 {
		t.Fatalf("mode %v", fi.Mode().Perm())
	}
	if state, _, _ := trayAgentInstall(home, "/Users/alex/bin/sftpx"); state != "unchanged" {
		t.Fatalf("second install: %q", state)
	}
	state, bak, err = trayAgentInstall(home, "/Users/alex/other/sftpx")
	if err != nil || state != "changed" || bak != path+".bak" {
		t.Fatalf("changed: %q %q %v", state, bak, err)
	}
	old, _ := os.ReadFile(bak)
	if !bytes.Equal(old, traymodel.AgentPlist("/Users/alex/bin/sftpx")) {
		t.Fatal("the old bytes were not kept in .bak")
	}
}

func TestTrayAgentUninstall(t *testing.T) {
	home := t.TempDir()
	path := traymodel.AgentPath(home)
	if state, err := trayAgentUninstall(home); state != "absent" || err != nil {
		t.Fatalf("absent: %q %v", state, err)
	}
	if _, _, err := trayAgentInstall(home, "/x/sftpx"); err != nil {
		t.Fatal(err)
	}
	if state, err := trayAgentUninstall(home); state != "removed" || err != nil {
		t.Fatalf("removed: %q %v", state, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("the file is still there")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("<plist>someone else</plist>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := trayAgentUninstall(home); err == nil || !strings.Contains(err.Error(), "does not look like an sftpx agent file") {
		t.Fatalf("foreign file: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("a file we did not write was removed")
	}
}

func TestTerminalLogArgs(t *testing.T) {
	args := terminalLogArgs("/Users/alex/bin/sftpx", "/Users/alex/it's é project")
	last := args[len(args)-1]
	want := `cd '/Users/alex/it'\''s é project' && '/Users/alex/bin/sftpx' log -f`
	if last != want {
		t.Fatalf("command line %q, want %q", last, want)
	}
	if args[len(args)-2] != "end run" {
		t.Fatalf("the command is not the last argument: %q", args)
	}
}

func TestTrayDarwinBranchOnAnyOS(t *testing.T) {
	prev := trayGOOS
	trayGOOS = "darwin"
	defer func() { trayGOOS = prev }()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SFTPX_TRAY_RUNKEY", "bad")
	var out, errb bytes.Buffer
	e := &env{stdin: strings.NewReader(""), stdout: &out, stderr: &errb}
	if code, err := e.cmdTray([]string{"--install"}); code != 0 || err != nil {
		t.Fatalf("install: %d %v", code, err)
	}
	if !strings.HasPrefix(out.String(), "installed: ") || !strings.Contains(out.String(), "launchctl bootstrap gui/") {
		t.Fatalf("install output: %q", out.String())
	}
	out.Reset()
	if code, _ := e.cmdTray([]string{"--install"}); code != 0 || !strings.Contains(out.String(), "already installed, not changed") {
		t.Fatalf("again: %q", out.String())
	}
	out.Reset()
	if code, _ := e.cmdTray([]string{"--uninstall"}); code != 0 || !strings.Contains(out.String(), "removed: ") {
		t.Fatalf("uninstall: %q", out.String())
	}
	out.Reset()
	if code, _ := e.cmdTray([]string{"--uninstall"}); code != 0 || !strings.Contains(out.String(), "not installed, nothing to remove") {
		t.Fatalf("uninstall again: %q", out.String())
	}
	if code, _ := e.cmdTray([]string{"--install", "--uninstall"}); code != 2 {
		t.Fatalf("both flags: %d", code)
	}
	if code, _ := e.cmdTray([]string{"x"}); code != 2 {
		t.Fatalf("positional: %d", code)
	}
}

func TestTrayLinuxMessageNamesBothSystems(t *testing.T) {
	prev := trayGOOS
	trayGOOS = "linux"
	defer func() { trayGOOS = prev }()
	for _, args := range [][]string{{}, {"--install"}, {"--uninstall"}, {"--no-restart"}} {
		var out, errb bytes.Buffer
		e := &env{stdin: strings.NewReader(""), stdout: &out, stderr: &errb}
		if code, _ := e.cmdTray(args); code != 2 {
			t.Fatalf("%v: code %d", args, code)
		}
		if msg := errb.String(); !strings.Contains(msg, "Windows and macOS") || !strings.Contains(msg, `"sftpx ps"`) {
			t.Fatalf("%v: %q", args, msg)
		}
	}
}
