package term

import (
	"bytes"
	"strings"
	"testing"
)

type countWriter struct {
	writes int
	buf    bytes.Buffer
}

func (c *countWriter) Write(p []byte) (int, error) {
	c.writes++
	return c.buf.Write(p)
}

func fixedSize(cols, rows int) func() (int, int) {
	return func() (int, int) { return cols, rows }
}

func TestANSIScreenEnterAndLeaveBytes(t *testing.T) {
	var w bytes.Buffer
	s := NewANSIScreen(&w, fixedSize(20, 6), false)
	s.Enter()
	if got := w.String(); got != "\x1b[?1049h\x1b[?25l\x1b[2J" {
		t.Errorf("Enter wrote %q", got)
	}
	w.Reset()
	s.Leave()
	if got := w.String(); got != "\x1b[0m\x1b[?25h\x1b[?1049l" {
		t.Errorf("Leave wrote %q", got)
	}
}

func TestANSIScreenOneWritePerFrame(t *testing.T) {
	var w countWriter
	s := NewANSIScreen(&w, fixedSize(10, 3), false)
	s.Draw([]Line{{Text: "a"}, {Text: "b"}, {Text: "c"}})
	if w.writes != 1 {
		t.Errorf("%d writes for one frame", w.writes)
	}
}

func TestANSIScreenCutsByWidthNotInsideRunes(t *testing.T) {
	var w bytes.Buffer
	s := NewANSIScreen(&w, fixedSize(6, 2), false)
	s.Draw([]Line{{Text: "日本語テキスト"}, {Text: "ab"}})
	out := w.String()
	if !strings.Contains(out, "日本 \r\n") {
		t.Errorf("wide text not cut at a rune boundary within 5 columns: %q", out)
	}
	if strings.Contains(out, "語") {
		t.Errorf("text beyond the width was drawn: %q", out)
	}
}

func TestANSIScreenStylesAndNoColor(t *testing.T) {
	var w bytes.Buffer
	s := NewANSIScreen(&w, fixedSize(20, 4), false)
	s.Draw([]Line{{Text: "b", Style: Bold}, {Text: "r", Style: Reverse}, {Text: "d", Style: Dim}, {Text: "w", Style: Warn}})
	out := w.String()
	for _, code := range []string{"\x1b[1m", "\x1b[7m", "\x1b[2m", "\x1b[33m"} {
		if !strings.Contains(out, code) {
			t.Errorf("style %q missing in %q", code, out)
		}
	}
	w.Reset()
	s = NewANSIScreen(&w, fixedSize(20, 4), true)
	s.Draw([]Line{{Text: "w", Style: Warn}, {Text: "b", Style: Bold}})
	out = w.String()
	if strings.Contains(out, "\x1b[33m") {
		t.Errorf("NO_COLOR kept the warning colour: %q", out)
	}
	if !strings.Contains(out, "\x1b[1m") {
		t.Errorf("NO_COLOR dropped bold, which is not a colour: %q", out)
	}
}

func TestANSIScreenClearsWhenFrameShrinks(t *testing.T) {
	var w bytes.Buffer
	s := NewANSIScreen(&w, fixedSize(20, 6), false)
	s.Draw([]Line{{Text: "a"}, {Text: "b"}, {Text: "c"}})
	if strings.Contains(w.String(), "\x1b[2J") {
		t.Fatal("first frame cleared the screen")
	}
	w.Reset()
	s.Draw([]Line{{Text: "too small"}})
	if !strings.Contains(w.String(), "\x1b[2J") {
		t.Errorf("a shorter frame did not clear the old rows: %q", w.String())
	}
}

func TestPlainScreenFormat(t *testing.T) {
	var w bytes.Buffer
	p := &PlainScreen{W: &w, Cols: 20, Rows: 4}
	p.Enter()
	p.Draw([]Line{{Text: "one   "}, {Text: "two", Style: Bold}})
	p.Draw([]Line{{Text: "three"}})
	p.Leave()
	want := "--- frame 1 ---\none\ntwo\n--- frame 2 ---\nthree\n"
	if w.String() != want {
		t.Errorf("PlainScreen wrote %q, want %q", w.String(), want)
	}
}
