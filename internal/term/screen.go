package term

import (
	"fmt"
	"io"
	"strings"
)

type Style uint8

const (
	Normal Style = iota
	Bold
	Reverse
	Dim
	Warn
)

type Line struct {
	Text  string
	Style Style
}

type Screen interface {
	Enter()
	Draw(lines []Line)
	Leave()
	Size() (cols, rows int)
}

var styleCode = map[Style]string{Bold: "\x1b[1m", Reverse: "\x1b[7m", Dim: "\x1b[2m", Warn: "\x1b[33m"}

// ansiScreen writes a whole frame in one Write. The last column stays empty so no line wraps.
type ansiScreen struct {
	w          io.Writer
	size       func() (int, int)
	noColor    bool
	shown      int
	cols, rows int
}

func NewANSIScreen(w io.Writer, size func() (int, int), noColor bool) Screen {
	return &ansiScreen{w: w, size: size, noColor: noColor}
}

func (s *ansiScreen) Size() (int, int) {
	return s.size()
}

func (s *ansiScreen) Enter() {
	io.WriteString(s.w, "\x1b[?1049h\x1b[?25l\x1b[2J")
}

func (s *ansiScreen) Leave() {
	io.WriteString(s.w, "\x1b[0m\x1b[?25h\x1b[?1049l")
}

func (s *ansiScreen) Draw(lines []Line) {
	cols, rows := s.size()
	width := max(cols-1, 1)
	var b strings.Builder
	b.WriteString("\x1b[H")
	if s.shown > 0 && (len(lines) < s.shown || cols != s.cols || rows != s.rows) {
		b.WriteString("\x1b[2J")
	}
	s.shown, s.cols, s.rows = len(lines), cols, rows
	for i, l := range lines {
		if i > 0 {
			b.WriteString("\r\n")
		}
		text := CutEnd(l.Text, width)
		if pad := width - StringWidth(text); pad > 0 {
			text += strings.Repeat(" ", pad)
		}
		code := styleCode[l.Style]
		if s.noColor && l.Style == Warn {
			code = ""
		}
		if l.Style != Normal && code != "" {
			b.WriteString(code)
			b.WriteString(text)
			b.WriteString("\x1b[0m")
		} else {
			b.WriteString(text)
		}
	}
	io.WriteString(s.w, b.String())
}

// PlainScreen prints each frame as text (tests and scripts); it draws no control sequences.
type PlainScreen struct {
	W      io.Writer
	Cols   int
	Rows   int
	frames int
}

func (p *PlainScreen) Size() (int, int) {
	return p.Cols, p.Rows
}

func (p *PlainScreen) Enter() {}

func (p *PlainScreen) Leave() {}

func (p *PlainScreen) Draw(lines []Line) {
	p.frames++
	fmt.Fprintf(p.W, "--- frame %d ---\n", p.frames)
	for _, l := range lines {
		fmt.Fprintln(p.W, strings.TrimRight(l.Text, " "))
	}
}
