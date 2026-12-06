package tray

import (
	"errors"
	"strings"
	"testing"
)

func TestNotifyArgsKeepTextAsData(t *testing.T) {
	text := "-quotes \" and \\ backslash\nnew line é"
	args := NotifyArgs("SFTP for Claude Code", text)
	want := []string{"-e", "on run argv", "-e", "display notification (item 2 of argv) with title (item 1 of argv)", "-e", "end run"}
	for i, w := range want {
		if args[i] != w {
			t.Fatalf("script line %d: %q", i, args[i])
		}
	}
	if len(args) != 8 || args[6] != "SFTP for Claude Code" || args[7] != text {
		t.Fatalf("title and text are not the last two items: %q", args)
	}
}

func TestCutNotifyUnits(t *testing.T) {
	long := strings.Repeat("a", 300)
	if got := cutNotify(long); utf16Units(got) != 250 || !strings.HasSuffix(got, "...") {
		t.Fatalf("ascii cut: %d units", utf16Units(got))
	}
	emoji := strings.Repeat("\U0001F600", 200)
	got := cutNotify(emoji)
	if utf16Units(got) > 250 || !strings.HasSuffix(got, "...") {
		t.Fatalf("emoji cut: %d units", utf16Units(got))
	}
	if strings.ContainsRune(got, '�') {
		t.Fatal("a pair was split")
	}
	if cutNotify("short") != "short" {
		t.Fatal("a short text changed")
	}
}

func TestCheckSession(t *testing.T) {
	aqua := func() (string, error) { return "Aqua", nil }
	env := func(set ...string) func(string) string {
		return func(k string) string {
			for _, s := range set {
				if s == k {
					return "1 2 3 4"
				}
			}
			return ""
		}
	}
	for _, k := range []string{"SSH_CONNECTION", "SSH_CLIENT", "SSH_TTY"} {
		if err := CheckSession(env(k), aqua); err == nil || !strings.Contains(err.Error(), "ssh session") {
			t.Errorf("%s: %v", k, err)
		}
	}
	for _, name := range []string{"LoginWindow", "Background", "System"} {
		mgr := func() (string, error) { return name, nil }
		if err := CheckSession(env(), mgr); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := CheckSession(env(), aqua); err != nil {
		t.Errorf("Aqua refused: %v", err)
	}
	if err := CheckSession(env(), func() (string, error) { return "", errors.New("no launchctl") }); err != nil {
		t.Errorf("an error should pass: %v", err)
	}
	if err := CheckSession(env(), func() (string, error) { return "", nil }); err != nil {
		t.Errorf("empty name should pass: %v", err)
	}
}
