package traymodel

import (
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

func utf16Len(s string) int {
	return len(utf16.Encode([]rune(s)))
}

// cutUTF16 shortens s to at most max UTF-16 units and ends it with "..." when it cut; it never splits a surrogate pair.
func cutUTF16(s string, max int) string {
	if utf16Len(s) <= max {
		return s
	}
	keep := max - 3
	var b strings.Builder
	units := 0
	for _, r := range s {
		n := utf16Len(string(r))
		if units+n > keep {
			break
		}
		b.WriteRune(r)
		units += n
	}
	return b.String() + "..."
}

// controlSafe replaces control characters with '?'.
func controlSafe(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || !utf8.ValidRune(r) {
			return '?'
		}
		return r
	}, s)
}
