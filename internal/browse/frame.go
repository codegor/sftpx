package browse

import (
	"fmt"
	"strings"
	"time"

	"sftpx/internal/term"
)

const (
	minCols = 20
	minRows = 7
)

var (
	normalHints = []string{"Enter open", "Left back", "d download", "D this folder", "/ filter", "r reload", "q quit"}
	filterHints = []string{"type to filter", "Enter open", "Esc clear", "Up/Down move"}
)

// layout says which optional columns fit; the name gets the rest. OWNER goes first, then MODIFIED, then SIZE.
type layout struct {
	size, mod, owner bool
	nameW            int
}

func layoutFor(width int) layout {
	l := layout{size: true, mod: true, owner: true}
	for {
		fixed := 2 + 2 + 7
		if l.size {
			fixed += 9 + 2
		}
		if l.mod {
			fixed += 16 + 2
		}
		if l.owner {
			fixed += 10 + 2
		}
		l.nameW = width - fixed
		if l.nameW >= 20 || !(l.owner || l.mod || l.size) {
			return l
		}
		switch {
		case l.owner:
			l.owner = false
		case l.mod:
			l.mod = false
		default:
			l.size = false
		}
	}
}

func padRight(s string, w int) string {
	s = term.CutEnd(s, w)
	if n := w - term.StringWidth(s); n > 0 {
		s += strings.Repeat(" ", n)
	}
	return s
}

func padLeft(s string, w int) string {
	if n := w - term.StringWidth(s); n > 0 {
		return strings.Repeat(" ", n) + s
	}
	return s
}

func humanSize(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	case n < 1024*1024*1024:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	default:
		return fmt.Sprintf("%.1f GB", float64(n)/(1024*1024*1024))
	}
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

func mtimeText(sec float64) string {
	return time.Unix(int64(sec), 0).Local().Format("2006-01-02 15:04")
}

func (m *Model) displayPath() string {
	if m.cwd == "." {
		return m.remote
	}
	return m.remote + "/" + m.cwd
}

// ellipsis is the mark for a cut in the middle: "…", or "~" on a console that cannot show UTF-8.
func (m *Model) ellipsis() string {
	if m.ascii {
		return "~"
	}
	return "…"
}

// Frame returns the text of the screen: exactly rows lines, each cut to the terminal width by the screen.
// Every text of the frame passes through term.Sanitize here, so no name or message from the server can move the
// cursor or change the colours.
func (m *Model) Frame(cols, rows int) []term.Line {
	if cols < minCols || rows < minRows {
		return []term.Line{{Text: fmt.Sprintf("terminal too small (need %dx%d)", minCols, minRows), Style: term.Warn}}
	}
	body := rows - 6
	m.body = max(body, 1)
	lines := []term.Line{
		{Text: term.CutMiddle(" sftpx browse  "+m.displayPath(), cols-1, m.ellipsis()), Style: term.Bold},
		{Text: m.countsLine(cols)},
	}
	l := layoutFor(cols - 1)
	lines = append(lines, term.Line{Text: m.headLine(l), Style: term.Bold})

	rs := m.rows()
	m.scroll(len(rs), body)
	var all []term.Line
	for i, r := range rs {
		all = append(all, m.rowLine(r, i == m.cursor, l))
	}
	if !m.hasEntryRow(rs) && m.haveCur {
		all = append(all, term.Line{Text: "  " + m.emptyText(), Style: term.Dim})
	}
	for i := 0; i < body; i++ {
		if j := m.top + i; j < len(all) {
			lines = append(lines, all[j])
		} else {
			lines = append(lines, term.Line{})
		}
	}

	status := term.Line{Text: m.status, Style: term.Normal}
	if m.warn && m.status != "" {
		status.Style = term.Warn
	}
	if m.hint != "" && m.status == "" {
		status = term.Line{Text: m.hint, Style: term.Dim}
	}
	lines = append(lines, term.Line{}, status, term.Line{Text: m.hintLine(cols), Style: term.Dim})
	for i := range lines {
		lines[i].Text = term.Sanitize(lines[i].Text)
	}
	return lines
}

func (m *Model) countsLine(cols int) string {
	var b strings.Builder
	if m.haveCur {
		var folders, files, links, matched int
		for _, e := range m.cur.Entries {
			switch e.Kind {
			case 'd':
				folders++
			case 'l':
				links++
			default:
				files++
			}
			if m.match(e.Name) {
				matched++
			}
		}
		if m.filter != "" {
			fmt.Fprintf(&b, "%d of %d match %q", matched, len(m.cur.Entries), m.filter)
		} else {
			b.WriteString(plural(folders, "folder", "folders") + ", " + plural(files, "file", "files"))
			if links > 0 {
				b.WriteString(", " + plural(links, "link", "links"))
			}
		}
		if m.cur.Truncated {
			fmt.Fprintf(&b, "   showing the first %d entries", len(m.cur.Entries))
		}
		if m.cur.Writable {
			fmt.Fprintf(&b, "   owner %s, writable", m.cur.Owner)
		} else {
			fmt.Fprintf(&b, "   owner %s, read-only for you", m.cur.Owner)
		}
	}
	left := b.String()
	right := ""
	if m.filtering {
		right = "filter: " + m.filter + "_"
	}
	if right == "" {
		return term.CutEnd(left, cols-1)
	}
	gap := cols - 1 - term.StringWidth(left) - term.StringWidth(right)
	if gap < 2 {
		return term.CutEnd(left+"  "+right, cols-1)
	}
	return left + strings.Repeat(" ", gap) + right
}

func (m *Model) headLine(l layout) string {
	var b strings.Builder
	b.WriteString("  " + padRight("NAME", l.nameW))
	if l.size {
		b.WriteString("  " + padLeft("SIZE", 9))
	}
	if l.mod {
		b.WriteString("  " + padRight("MODIFIED", 16))
	}
	if l.owner {
		b.WriteString("  " + padRight("OWNER", 10))
	}
	b.WriteString("  " + padRight("MARK", 7))
	return b.String()
}

func (m *Model) rowLine(r row, selected bool, l layout) term.Line {
	prefix := "  "
	if selected {
		prefix = "> "
	}
	style := term.Normal
	if selected {
		style = term.Reverse
	}
	switch r.kind {
	case rowUp:
		return term.Line{Text: prefix + "..", Style: style}
	case rowAction:
		return term.Line{Text: prefix + "[ download this folder: " + m.cwd + " ]", Style: style}
	}
	e := m.cur.Entries[r.idx]
	if !selected && (e.Ignored || e.Kind == 'l') {
		style = term.Dim
	}
	name := e.Name
	switch e.Kind {
	case 'd':
		name += "/"
	case 'l':
		name += "@"
	}
	size := "-"
	if e.Kind == 'f' {
		size = humanSize(e.Size)
	}
	var marks []string
	if !e.Writable {
		marks = append(marks, "!ro")
	}
	if e.Ignored {
		marks = append(marks, "ign")
	}
	if e.Kind == 'l' {
		marks = append(marks, "lnk")
	}
	var b strings.Builder
	b.WriteString(prefix + padRight(term.CutMiddle(name, l.nameW, m.ellipsis()), l.nameW))
	if l.size {
		b.WriteString("  " + padLeft(size, 9))
	}
	if l.mod {
		b.WriteString("  " + padRight(mtimeText(e.Mtime), 16))
	}
	if l.owner {
		b.WriteString("  " + padRight(e.Owner, 10))
	}
	b.WriteString("  " + padRight(strings.Join(marks, " "), 7))
	return term.Line{Text: b.String(), Style: style}
}

func (m *Model) hasEntryRow(rs []row) bool {
	for _, r := range rs {
		if r.kind == rowEntry {
			return true
		}
	}
	return false
}

func (m *Model) emptyText() string {
	if len(m.cur.Entries) == 0 {
		return "(empty folder)"
	}
	return fmt.Sprintf("(nothing matches %q)", m.filter)
}

// scroll keeps the cursor row inside the body.
func (m *Model) scroll(total, body int) {
	if m.cursor < m.top {
		m.top = m.cursor
	}
	if m.cursor >= m.top+body {
		m.top = m.cursor - body + 1
	}
	if m.top > total-body {
		m.top = max(total-body, 0)
	}
	if m.top < 0 {
		m.top = 0
	}
}

func (m *Model) hintLine(cols int) string {
	hints := normalHints
	if m.filtering {
		hints = filterHints
	}
	h := append([]string(nil), hints...)
	for len(h) > 0 && term.StringWidth(strings.Join(h, "  ")) > cols-1 {
		h = h[:len(h)-1]
	}
	return strings.Join(h, "  ")
}
