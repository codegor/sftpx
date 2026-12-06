package browse

import (
	"strings"
	"testing"
	"time"

	"sftpx/internal/term"
)

// goldenDir has every kind of row: a plain folder, a not-writable one, an ignored one that is also not writable, a
// link, a read-only file with a size, and a name too long for any width.
func goldenDir() Dir {
	at := func(d, hm string) float64 {
		tm, err := time.ParseInLocation("2006-01-02 15:04", d+" "+hm, time.UTC)
		if err != nil {
			panic(err)
		}
		return float64(tm.Unix())
	}
	return Dir{Path: ".", Owner: "alex", Writable: true, Entries: []Entry{
		{Name: "routes", Kind: 'd', Mtime: at("2026-11-30", "12:01"), Owner: "alex", Writable: true},
		{Name: "cache", Kind: 'd', Mtime: at("2026-11-29", "09:00"), Owner: "root"},
		{Name: "vendor", Kind: 'd', Mtime: at("2026-11-28", "17:45"), Owner: "root", Ignored: true},
		{Name: "current", Kind: 'l', Mtime: at("2026-11-30", "12:00"), Owner: "alex", Writable: true},
		{Name: "app.php", Kind: 'f', Size: 1127, Mtime: at("2026-11-30", "12:01"), Owner: "root"},
		{Name: "application-configuration-for-the-production-cluster-eu-west-primary.yaml", Kind: 'f', Size: 3 * 1024 * 1024, Mtime: at("2026-11-27", "08:30"), Owner: "alex", Writable: true},
	}}
}

// frameText joins the frame without the blanks that pad each line, so a golden text can be read and edited.
func frameText(lines []term.Line) string {
	out := texts(lines)
	for i := range out {
		out[i] = strings.TrimRight(out[i], " ")
	}
	return strings.Join(out, "\n")
}

func utcModel(t *testing.T) *Model {
	t.Helper()
	old := time.Local
	time.Local = time.UTC
	t.Cleanup(func() { time.Local = old })
	m := New("srv:/var/www/project", time.Now)
	m.Start(".")
	m.Loaded(".", goldenDir(), nil)
	return m
}

func TestFrameGolden(t *testing.T) {
	cases := []struct {
		cols, rows int
		want       string
	}{
		{120, 30, ` sftpx browse  srv:/var/www/project
3 folders, 2 files, 1 link   owner alex, writable
  NAME                                                                      SIZE  MODIFIED          OWNER       MARK
  [ download this folder: . ]
> routes/                                                                      -  2026-11-30 12:01  alex
  cache/                                                                       -  2026-11-29 09:00  root        !ro
  vendor/                                                                      -  2026-11-28 17:45  root        !ro ign
  current@                                                                     -  2026-11-30 12:00  alex        lnk
  app.php                                                                 1.1 KB  2026-11-30 12:01  root        !ro
  application-configuration-for-the…tion-cluster-eu-west-primary.yaml     3.0 MB  2026-11-27 08:30  alex



















Enter open  Left back  d download  D this folder  / filter  r reload  q quit`},
		{80, 24, ` sftpx browse  srv:/var/www/project
3 folders, 2 files, 1 link   owner alex, writable
  NAME                              SIZE  MODIFIED          OWNER       MARK
  [ download this folder: . ]
> routes/                              -  2026-11-30 12:01  alex
  cache/                               -  2026-11-29 09:00  root        !ro
  vendor/                              -  2026-11-28 17:45  root        !ro ign
  current@                             -  2026-11-30 12:00  alex        lnk
  app.php                         1.1 KB  2026-11-30 12:01  root        !ro
  application-c…-primary.yaml     3.0 MB  2026-11-27 08:30  alex













Enter open  Left back  d download  D this folder  / filter  r reload  q quit`},
		{60, 20, ` sftpx browse  srv:/var/www/project
3 folders, 2 files, 1 link   owner alex, writable
  NAME                                        SIZE  MARK
  [ download this folder: . ]
> routes/                                        -
  cache/                                         -  !ro
  vendor/                                        -  !ro ign
  current@                                       -  lnk
  app.php                                   1.1 KB  !ro
  application-config…-west-primary.yaml     3.0 MB









Enter open  Left back  d download  D this folder  / filter`},
		{40, 12, ` sftpx browse  srv:/var/www/project
3 folders, 2 files, 1 link   owner alex
  NAME                          MARK
  [ download this folder: . ]
> routes/
  cache/                        !ro
  vendor/                       !ro ign
  current@                      lnk
  app.php                       !ro


Enter open  Left back  d download`},
	}
	for _, c := range cases {
		m := utcModel(t)
		if got := frameText(m.Frame(c.cols, c.rows)); got != c.want {
			t.Errorf("%dx%d frame:\n got:\n%s\nwant:\n%s", c.cols, c.rows, got, c.want)
		}
	}
}

func TestFrameTooSmallGolden(t *testing.T) {
	m := utcModel(t)
	for _, size := range [][2]int{{19, 5}, {19, 30}, {120, 6}} {
		lines := m.Frame(size[0], size[1])
		if got := frameText(lines); got != "terminal too small (need 20x7)" || lines[0].Style != term.Warn {
			t.Errorf("%dx%d: %q style %v", size[0], size[1], got, lines[0].Style)
		}
	}
}

func TestFrameStyles(t *testing.T) {
	lines := utcModel(t).Frame(80, 24)
	want := map[int]term.Style{0: term.Bold, 1: term.Normal, 2: term.Bold, 3: term.Normal, 4: term.Reverse, 5: term.Normal, 6: term.Dim, 7: term.Dim, 8: term.Normal}
	for i, style := range want {
		if lines[i].Style != style {
			t.Errorf("line %d (%q): style %v, want %v", i, lines[i].Text, lines[i].Style, style)
		}
	}
}

func TestFrameStatusWinsOverTheHint(t *testing.T) {
	now := time.Unix(1700000000, 0)
	m := New("srv:/var/www/project", func() time.Time { return now })
	m.SetHint("HINT-TEXT")
	m.Start(".")
	status := func() string { lines := m.Frame(80, 24); return lines[len(lines)-2].Text }
	if got := status(); got != "connecting to srv ..." {
		t.Errorf("while connecting the status line is %q", got)
	}
	now = now.Add(3 * time.Second)
	m.Tick()
	if got := status(); got != "connecting to srv ... 3 s (Esc cancels)" {
		t.Errorf("on a slow first connection the status line is %q", got)
	}
	m.Loaded(".", goldenDir(), nil)
	if got := status(); got != "HINT-TEXT" {
		t.Errorf("with an empty status the hint shows, got %q", got)
	}
	m.Key(term.Key{Kind: term.KeyRune, Rune: 'j'})
	if got := status(); got != "" {
		t.Errorf("after a key the hint is gone, got %q", got)
	}
}
