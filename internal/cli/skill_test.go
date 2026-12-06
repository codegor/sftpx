package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteSkillStates(t *testing.T) {
	root := t.TempDir()
	status, err := writeSkill(root, "1.2.3")
	if err != nil || status != skillWritten {
		t.Fatalf("first write: %q %v", status, err)
	}
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(skillRel)))
	if err != nil || string(data) != skillText("1.2.3") {
		t.Fatalf("file does not match skillText: %v", err)
	}
	if status, _ := writeSkill(root, "1.2.3"); status != skillSame {
		t.Fatalf("same content: %q", status)
	}
	if status, _ := writeSkill(root, "9.9.9"); status != skillOtherText {
		t.Fatalf("other version must not overwrite: %q", status)
	}
	if got, _ := os.ReadFile(filepath.Join(root, filepath.FromSlash(skillRel))); string(got) != skillText("1.2.3") {
		t.Fatal("an existing skill was overwritten")
	}
}

func TestSkillTextShape(t *testing.T) {
	text := skillText("0.1.0")
	if !strings.HasPrefix(text, "---\nname: sftpx\ndescription: ") {
		t.Fatalf("front matter: %q", text[:40])
	}
	if !strings.Contains(text, "<!-- written by sftpx 0.1.0 -->") {
		t.Fatal("version line missing")
	}
	if strings.Contains(text, "VERSION") || strings.Contains(text, "~") {
		t.Fatal("a placeholder was left in the text")
	}
	if !strings.Contains(text, "`sftpx wait`") {
		t.Fatal("backticks were not restored")
	}
}

func TestSkillTeachesWaitFlagsAndExitCodes(t *testing.T) {
	text := skillText("0.1.0")
	for _, want := range []string{"sftpx wait", "--json", "Exit code", "-y", "-f", "--all", "--delete", "sftpx up -f", "sftpx down -f", "Held deletes"} {
		if !strings.Contains(text, want) {
			t.Errorf("skill lacks %q", want)
		}
	}
	if !strings.HasPrefix(text, "---\n") || strings.Count(text, "\n---\n") < 1 {
		t.Fatal("front matter is not closed")
	}
}

func TestSkillNamesTrayOnBothSystems(t *testing.T) {
	if !strings.Contains(skillText("1.2.3"), "Never run `sftpx tray` (it is an icon for the owner on Windows and macOS).") {
		t.Fatal("the skill does not say that the tray is an icon on Windows and macOS")
	}
}
