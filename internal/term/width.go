package term

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// RuneWidth is an approximation of the terminal columns of r: 2 for wide East Asian ranges, 0 for combining marks.
func RuneWidth(r rune) int {
	switch {
	case r == 0x200d, unicode.Is(unicode.Mn, r), unicode.Is(unicode.Me, r):
		return 0
	case r >= 0x1100 && r <= 0x115f, r >= 0x2e80 && r <= 0xa4cf, r >= 0xac00 && r <= 0xd7a3,
		r >= 0xf900 && r <= 0xfaff, r >= 0xfe30 && r <= 0xfe6f, r >= 0xff00 && r <= 0xff60,
		r >= 0xffe0 && r <= 0xffe6, r >= 0x1f300 && r <= 0x1faff, r >= 0x20000 && r <= 0x3fffd:
		return 2
	}
	return 1
}

func StringWidth(s string) int {
	n := 0
	for _, r := range s {
		n += RuneWidth(r)
	}
	return n
}

// Sanitize makes server text safe to print: control characters, invalid UTF-8 and line separators become '?'.
func Sanitize(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		i += n
		switch {
		case r == utf8.RuneError && n == 1:
			b.WriteByte('?')
		case r < 0x20, r >= 0x7f && r <= 0x9f, r == 0x2028, r == 0x2029:
			b.WriteByte('?')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// CutEnd keeps the longest prefix of s that fits in width columns.
func CutEnd(s string, width int) string {
	w := 0
	for i, r := range s {
		w += RuneWidth(r)
		if w > width {
			return s[:i]
		}
	}
	return s
}

// CutMiddle shortens s to width columns with ellipsis in the middle, keeping the end (the extension of a name).
func CutMiddle(s string, width int, ellipsis string) string {
	if StringWidth(s) <= width {
		return s
	}
	ew := StringWidth(ellipsis)
	if width <= ew {
		return CutEnd(ellipsis, width)
	}
	keep := width - ew
	head := (keep + 1) / 2
	tail := keep - head
	start := CutEnd(s, head)
	rs := []rune(s)
	var tailRunes []rune
	w := 0
	for i := len(rs) - 1; i >= 0; i-- {
		rw := RuneWidth(rs[i])
		if w+rw > tail {
			break
		}
		w += rw
		tailRunes = append([]rune{rs[i]}, tailRunes...)
	}
	return start + ellipsis + string(tailRunes)
}
