package traymodel

import (
	"fmt"
	"strings"

	"sftpx/internal/proj"
)

const maxTooltipUnits = 127

// Tooltip is the three-line hover text of the icon (part 6, 3.2).
func Tooltip(infos []proj.Info) string {
	lines := []string{"SFTP for Claude Code", tooltipStates(infos)}
	if len(infos) > 0 {
		if l3 := tooltipIssues(infos); l3 != "" {
			lines = append(lines, l3)
		}
	}
	s := strings.Join(lines, "\n")
	if utf16Len(s) <= maxTooltipUnits {
		return s
	}
	if len(lines) == 3 {
		lines = lines[:2]
		s = strings.Join(lines, "\n")
		if utf16Len(s) <= maxTooltipUnits {
			return s
		}
	}
	budget := maxTooltipUnits - utf16Len(lines[0]) - 1
	lines[1] = cutUTF16(lines[1], budget)
	return strings.Join(lines, "\n")
}

func tooltipStates(infos []proj.Info) string {
	if len(infos) == 0 {
		return `no projects: run "sftpx init" in a project folder`
	}
	c := proj.Summarise(infos)
	var parts []string
	add := func(n int, word string) {
		if n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, word))
		}
	}
	add(c.Running, "running")
	add(c.Starting, "starting")
	add(c.Stopped, "stopped")
	add(c.Problem, "problem")
	add(c.Missing, "missing")
	return strings.Join(parts, ", ")
}

func tooltipIssues(infos []proj.Info) string {
	conflicts, problems, held, poll := 0, 0, 0, 0
	for _, in := range infos {
		conflicts += len(in.Conflicts)
		problems += len(in.Problems)
		held += in.HeldDeletes
		if in.ModeReason != "" {
			poll++
		}
	}
	var parts []string
	if conflicts > 0 {
		parts = append(parts, countOf(conflicts, "conflict"))
	}
	if problems > 0 {
		parts = append(parts, countOf(problems, "problem"))
	}
	if held > 0 {
		parts = append(parts, fmt.Sprintf("%d delete(s) held", held))
	}
	if poll > 0 {
		parts = append(parts, fmt.Sprintf("%d in poll mode", poll))
	}
	return strings.Join(parts, ", ")
}

func countOf(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", word)
	}
	return fmt.Sprintf("%d %ss", n, word)
}
