package traymodel

import (
	"fmt"

	"sftpx/internal/proj"
)

// Result is the outcome of one action. Name is the project name; Message is the text the user reads.
type Result struct {
	Path    string
	Name    string
	OK      bool
	Message string
}

// RestartHint is the balloon text of --no-restart: the projects a restart would start. "" when there are none.
func RestartHint(infos []proj.Info) string {
	switch n := len(RestartTargets(infos)); n {
	case 0:
		return ""
	case 1:
		return "1 project ended without stopping (a restart?): choose Start all in the tray menu"
	default:
		return fmt.Sprintf("%d projects ended without stopping (a restart?): choose Start all in the tray menu", n)
	}
}

// BatchSummary is the text of a finished batch; failed is true when the balloon is a warning. kind is "Start all",
// "Stop all" or "Restart". A successful Start all has no balloon (the caller checks failed and kind).
func BatchSummary(kind string, results []Result) (text string, failed bool) {
	ok := 0
	var bad []Result
	for _, r := range results {
		if r.OK {
			ok++
		} else {
			bad = append(bad, r)
		}
	}
	verb := "started"
	if kind == "Stop all" {
		verb = "stopped"
	}
	if len(bad) == 0 {
		if kind == "Restart" {
			return fmt.Sprintf("Restart: %d %s started again after a restart", ok, plural(ok, "watch")), false
		}
		return fmt.Sprintf("%s: %d %s", kind, ok, verb), false
	}
	first := bad[0]
	name := first.Name
	if name == "" {
		name = first.Path
	}
	text = fmt.Sprintf("%s: %d %s, %d failed: %s: %s", kind, ok, verb, len(bad), name, controlSafe(first.Message))
	if len(bad) > 1 {
		text += fmt.Sprintf(" (+%d more, see ~/.sftpx/tray.log)", len(bad)-1)
	}
	return cutUTF16(text, 250), true
}

func plural(n int, word string) string {
	if n == 1 {
		return word
	}
	return word + "es"
}
