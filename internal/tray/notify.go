package tray

import (
	"strings"
)

const notifyUnits = 250

// NotifyArgs are the osascript arguments of one notification (part 7, 5.6). The title is argv item 1 and the text
// item 2: osascript stops reading options at the first word that is not one, and the text is data, never script.
func NotifyArgs(title, text string) []string {
	return []string{
		"-e", "on run argv",
		"-e", "display notification (item 2 of argv) with title (item 1 of argv)",
		"-e", "end run",
		title,
		cutNotify(text),
	}
}

// cutNotify keeps at most notifyUnits UTF-16 units and ends a cut text with "...", never splitting a surrogate pair.
func cutNotify(s string) string {
	if utf16Units(s) <= notifyUnits {
		return s
	}
	var b strings.Builder
	units := 0
	for _, r := range s {
		n := utf16Units(string(r))
		if units+n > notifyUnits-3 {
			break
		}
		b.WriteRune(r)
		units += n
	}
	return b.String() + "..."
}

func utf16Units(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	return n
}
