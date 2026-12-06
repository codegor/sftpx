package browse

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"sftpx/internal/term"
)

// loadedModel returns a model that shows dir with the given entries (folders first, as the listing gives them).
func loadedModel(dir Dir) *Model {
	m := New("srv:/var/www/project", time.Now)
	m.Start(".")
	m.Loaded(".", dir, nil)
	return m
}

func rootOf(n int) Dir {
	d := Dir{Path: ".", Owner: "alex", Writable: true}
	for i := 0; i < n; i++ {
		d.Entries = append(d.Entries, Entry{Name: fmt.Sprintf("file-%03d.txt", i), Kind: 'f', Size: int64(i), Owner: "alex", Writable: true})
	}
	return d
}

func texts(lines []term.Line) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = l.Text
	}
	return out
}

func TestFrameHasExactlyRowsLinesAndNoLineIsTooWide(t *testing.T) {
	m := loadedModel(rootOf(30))
	for _, size := range [][2]int{{120, 30}, {80, 24}, {60, 20}, {40, 12}} {
		cols, rows := size[0], size[1]
		lines := m.Frame(cols, rows)
		if len(lines) != rows {
			t.Errorf("%dx%d: %d lines, want %d", cols, rows, len(lines), rows)
		}
		for _, l := range lines {
			if w := term.StringWidth(l.Text); w > cols-1 {
				t.Errorf("%dx%d: line of width %d: %q", cols, rows, w, l.Text)
			}
		}
	}
}

func TestFrameSmallSizes(t *testing.T) {
	m := loadedModel(rootOf(3))
	lines := m.Frame(19, 5)
	if len(lines) != 1 || lines[0].Text != "terminal too small (need 20x7)" {
		t.Errorf("19x5 frame %q", texts(lines))
	}
	if n := len(m.Frame(80, 6)); n != 1 {
		t.Errorf("6 rows gave %d lines, want the one-line frame", n)
	}
	if n := len(m.Frame(20, 7)); n != 7 {
		t.Errorf("20x7 gave %d lines", n)
	}
}

func TestFrameColumnsDropByWidth(t *testing.T) {
	m := loadedModel(rootOf(3))
	wide := m.Frame(120, 30)[2].Text
	if !strings.Contains(wide, "SIZE") || !strings.Contains(wide, "OWNER") || !strings.Contains(wide, "MODIFIED") {
		t.Errorf("120 columns lack a column: %q", wide)
	}
	narrow := m.Frame(40, 12)[2].Text
	if strings.Contains(narrow, "OWNER") {
		t.Errorf("40 columns still show OWNER: %q", narrow)
	}
	if !strings.Contains(narrow, "MARK") {
		t.Errorf("40 columns lost the MARK column: %q", narrow)
	}
}

func TestFrameCountsAreHiddenBeforeTheFirstListing(t *testing.T) {
	m := New("srv:/var/www/project", time.Now)
	m.Start(".")
	lines := m.Frame(80, 24)
	if strings.Contains(lines[1].Text, "folders") {
		t.Errorf("counts before the first listing: %q", lines[1].Text)
	}
	if !strings.Contains(lines[len(lines)-2].Text, "connecting to srv ...") {
		t.Errorf("no connecting text: %q", lines[len(lines)-2].Text)
	}
}

func TestFrameCountsUseSingularForOne(t *testing.T) {
	d := Dir{Path: ".", Owner: "alex", Writable: true, Entries: []Entry{
		{Name: "a", Kind: 'd', Owner: "alex", Writable: true},
		{Name: "b", Kind: 'f', Owner: "alex", Writable: true},
	}}
	line := loadedModel(d).Frame(80, 24)[1].Text
	if !strings.Contains(line, "1 folder, 1 file") {
		t.Errorf("counts %q", line)
	}
}

func TestFrameSanitizesEveryServerText(t *testing.T) {
	d := Dir{Path: ".", Owner: "ro\x1b[31mot", Entries: []Entry{
		{Name: "a\x1b[31mRED", Kind: 'd', Owner: "eg\u009b31mo", Writable: true},
		{Name: "a\u009b31mRED2", Kind: 'f', Size: 1, Owner: "alex"},
		{Name: "tab\tand\nnewline\u2028", Kind: 'f', Owner: "alex", Writable: true},
	}}
	m := loadedModel(d)
	m.Key(term.Key{Kind: term.KeyEnter})
	m.Loaded("a\x1b[31mRED", Dir{Path: "a\x1b[31mRED", Owner: "eg\u009bo"}, &DirErr{Kind: "denied", Text: "cannot read x\x1b[2J (owner \u009bo)"})
	lines := m.Frame(80, 24)
	all := strings.Join(texts(lines), "\n")
	for _, text := range texts(lines) {
		for _, r := range text {
			if r < 0x20 || (r >= 0x7f && r <= 0x9f) || r == 0x2028 || r == 0x2029 {
				t.Fatalf("control rune %U in the frame line %q", r, text)
			}
		}
	}
	for _, want := range []string{"a?[31mRED", "cannot read x?[2J (owner ?o)"} {
		if !strings.Contains(all, want) {
			t.Errorf("frame lacks %q:\n%s", want, all)
		}
	}
}

func TestFrameAsciiEllipsisOnNonUTF8Console(t *testing.T) {
	name := strings.Repeat("long-name-", 8) + "end.txt"
	d := Dir{Path: ".", Owner: "alex", Writable: true, Entries: []Entry{{Name: name, Kind: 'f', Owner: "alex", Writable: true}}}
	m := loadedModel(d)
	if !strings.Contains(m.Frame(40, 12)[4].Text, "…") {
		t.Fatalf("UTF-8 ellipsis missing: %q", m.Frame(40, 12)[4].Text)
	}
	m.SetASCII(true)
	row := m.Frame(40, 12)[4].Text
	if strings.Contains(row, "…") || !strings.Contains(row, "~") || !strings.Contains(row, "end.txt") {
		t.Errorf("non-UTF-8 console row %q", row)
	}
}

func TestFrameScrollKeepsTheCursorVisible(t *testing.T) {
	m := loadedModel(rootOf(100))
	m.Key(term.Key{Kind: term.KeyEnd})
	lines := m.Frame(80, 24)
	found := false
	for _, l := range lines {
		if strings.HasPrefix(l.Text, "> ") && strings.Contains(l.Text, "file-099.txt") {
			found = true
		}
	}
	if !found {
		t.Errorf("the last entry is not visible after End:\n%s", strings.Join(texts(lines), "\n"))
	}
	m.Key(term.Key{Kind: term.KeyHome})
	if !strings.Contains(strings.Join(texts(m.Frame(80, 24)), "\n"), "[ download this folder: . ]") {
		t.Error("Home does not show the top rows")
	}
}

func TestFrameFilterModeFooterAndCount(t *testing.T) {
	m := loadedModel(rootOf(12))
	m.Key(term.Key{Kind: term.KeyRune, Rune: '/'})
	m.Key(term.Key{Kind: term.KeyRune, Rune: '1'})
	lines := m.Frame(80, 24)
	if !strings.Contains(lines[1].Text, `3 of 12 match "1"`) {
		t.Errorf("count line %q", lines[1].Text)
	}
	if !strings.Contains(lines[len(lines)-1].Text, "type to filter") {
		t.Errorf("footer %q", lines[len(lines)-1].Text)
	}
}

func TestFrameLinkAndIgnoredMarks(t *testing.T) {
	d := Dir{Path: ".", Owner: "alex", Writable: true, Entries: []Entry{
		{Name: "vendor", Kind: 'd', Ignored: true, Owner: "alex", Writable: true},
		{Name: "current", Kind: 'l', Owner: "alex", Writable: true},
		{Name: "app.php", Kind: 'f', Size: 1127, Owner: "root"},
	}}
	lines := strings.Join(texts(loadedModel(d).Frame(120, 30)), "\n")
	for _, want := range []string{"vendor/", "ign", "current@", "lnk", "app.php", "!ro", "1.1 KB"} {
		if !strings.Contains(lines, want) {
			t.Errorf("frame lacks %q:\n%s", want, lines)
		}
	}
}
