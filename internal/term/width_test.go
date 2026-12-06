package term

import (
	"bytes"
	"testing"
)

func TestSanitizeReplacesControlsAndInvalidUTF8(t *testing.T) {
	if got := Sanitize("a\x1bb\tc\u2028"); got != "a?b?c?" {
		t.Errorf("Sanitize = %q", got)
	}
	if got := Sanitize("x\xffy"); got != "x?y" {
		t.Errorf("invalid byte = %q", got)
	}
}

func TestWidths(t *testing.T) {
	if StringWidth("日本") != 4 || StringWidth("abc") != 3 {
		t.Errorf("StringWidth wrong")
	}
	if RuneWidth('\u0301') != 0 {
		t.Errorf("combining mark has width %d", RuneWidth('\u0301'))
	}
	if got := CutEnd("日本語", 4); got != "日本" {
		t.Errorf("CutEnd = %q", got)
	}
}

func TestCutMiddleKeepsExtension(t *testing.T) {
	got := CutMiddle("abcdefghij.txt", 8, "…")
	if got != "abcd…txt" {
		t.Errorf("CutMiddle = %q", got)
	}
	if CutMiddle("short", 8, "…") != "short" {
		t.Errorf("short name changed")
	}
}

func TestANSIScreenDrawPadsAndStyles(t *testing.T) {
	var buf bytes.Buffer
	s := NewANSIScreen(&buf, func() (int, int) { return 5, 3 }, false)
	s.Draw([]Line{{Text: "ab", Style: Bold}, {Text: "cdefgh"}})
	want := "\x1b[H\x1b[1mab  \x1b[0m\r\ncdef"
	if buf.String() != want {
		t.Errorf("Draw = %q, want %q", buf.String(), want)
	}
}
