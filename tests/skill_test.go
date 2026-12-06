package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestInitClaudeWritesSkillAndNeverOverwrites: init --claude writes the skill of this version, a second run leaves
// it alone, and an edited file stays edited with the hint to delete it.
func TestInitClaudeWritesSkillAndNeverOverwrites(t *testing.T) {
	s := newSandbox(t)
	r := s.run(t, s.proj, "init", "--host", "srv", "--remote-path", s.remote, "--claude")
	expectCode(t, r, 0)
	const skillLine = ".claude/skills/sftpx/SKILL.md"
	if !strings.Contains(r.out, "wrote "+skillLine) {
		t.Fatalf("stdout lacks the skill line:\n%s", r.out)
	}
	path := filepath.Join(s.proj, ".claude", "skills", "sftpx", "SKILL.md")
	text := fileText(path)
	version := strings.Fields(s.run(t, s.proj, "version").out)[1]
	if !strings.HasPrefix(text, "---\nname: sftpx\n") || !strings.Contains(text, "<!-- written by sftpx "+version+" -->") {
		t.Fatalf("skill front matter or version line missing:\n%s", text)
	}
	if !strings.Contains(text, "`sftpx wait`") || !strings.Contains(text, "--json") {
		t.Fatalf("skill does not teach wait and --json:\n%s", text)
	}

	again := s.run(t, s.proj, "init", "--claude")
	expectCode(t, again, 0)
	if !strings.Contains(again.out, "exists, not changed: "+skillLine) || strings.Contains(again.out, "wrote "+skillLine) {
		t.Fatalf("second run:\n%s", again.out)
	}

	edited := "my own notes\n"
	if err := os.WriteFile(path, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	third := s.run(t, s.proj, "init", "--claude")
	expectCode(t, third, 0)
	if !strings.Contains(third.out, "exists, not changed: "+skillLine+" (delete it and run") {
		t.Fatalf("a changed skill must say so:\n%s", third.out)
	}
	if got := fileText(path); got != edited {
		t.Fatalf("the edited skill was overwritten with %q", got)
	}
}
