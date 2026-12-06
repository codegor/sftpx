package cli

import (
	"strings"
	"testing"
)

func TestSkillTellsAgentsToBrowseWithJSON(t *testing.T) {
	text := skillText("1.0.0")
	if !strings.Contains(text, "sftpx browse [path] --json") || !strings.Contains(text, "never plain") {
		t.Errorf("the skill lacks the browse line:\n%s", text)
	}
}
