package browse

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"sftpx/internal/term"
)

var t0 = time.Unix(1700000000, 0)

func fixture() map[string]Dir {
	return map[string]Dir{
		".": {Entries: []Entry{
			{Name: "app", Kind: 'd', Writable: true},
			{Name: "node_modules", Kind: 'd', Ignored: true, Writable: true},
			{Name: "README.md", Kind: 'f', Size: 3, Writable: true},
		}, Writable: true, Owner: "alex"},
		"app": {Entries: []Entry{
			{Name: "routes", Kind: 'd', Writable: true},
			{Name: "app.php", Kind: 'f', Size: 9, Writable: false},
		}, Writable: true, Owner: "alex"},
	}
}

// answer runs the list commands of cmds against dirs, the way Run does, and returns the commands of the answers.
func answer(m *Model, dirs map[string]Dir, cmds []Cmd) []Cmd {
	var next []Cmd
	for _, c := range cmds {
		if c.Op != "list" {
			next = append(next, c)
			continue
		}
		d, ok := dirs[c.Dir]
		if !ok {
			next = append(next, m.Loaded(c.Dir, Dir{}, &DirErr{Kind: "not-folder", Text: "gone"})...)
			continue
		}
		next = append(next, m.Loaded(c.Dir, d, nil)...)
	}
	return next
}

func started(t *testing.T) (*Model, map[string]Dir) {
	t.Helper()
	dirs := fixture()
	m := New("srv:/var/www", func() time.Time { return t0 })
	m.SetConfigFile(".sftpx/config.json")
	answer(m, dirs, m.Start("."))
	if m.Cwd() != "." || m.Done() {
		t.Fatalf("not at root after start: cwd %q done %v", m.Cwd(), m.Done())
	}
	return m, dirs
}

func key(r rune) term.Key {
	return term.Key{Kind: term.KeyRune, Rune: r}
}

func selectedName(m *Model) string {
	if e, ok := m.selectedEntry(); ok {
		return e.Name
	}
	return "<action>"
}

func TestOpenFolderAndChooseIt(t *testing.T) {
	m, dirs := started(t)
	if selectedName(m) != "app" {
		t.Fatalf("cursor starts on %q, want app", selectedName(m))
	}
	answer(m, dirs, m.Key(term.Key{Kind: term.KeyEnter}))
	if m.Cwd() != "app" {
		t.Fatalf("cwd %q after Enter", m.Cwd())
	}
	m.Key(key('D'))
	if c := m.Choice(); c == nil || c.Path != "app" || !c.IsDir || !m.Done() {
		t.Errorf("choice %+v", c)
	}
}

func TestDOnFileGivesFileChoiceAndIgnoredIsRefused(t *testing.T) {
	m, _ := started(t)
	m.Key(key('G'))
	m.Key(key('d'))
	if c := m.Choice(); c == nil || c.Path != "README.md" || c.IsDir {
		t.Errorf("file choice %+v", c)
	}

	m, _ = started(t)
	m.Key(key('j'))
	m.Key(key('d'))
	if m.Choice() != nil || !strings.Contains(m.status, "ignored by") {
		t.Errorf("ignored: choice %+v status %q", m.Choice(), m.status)
	}
}

func TestLeftAtRootAndBackKeepsCursor(t *testing.T) {
	m, dirs := started(t)
	m.Key(term.Key{Kind: term.KeyLeft})
	if !strings.Contains(m.status, "at the top") {
		t.Errorf("status %q", m.status)
	}
	answer(m, dirs, m.Key(term.Key{Kind: term.KeyEnter}))
	answer(m, dirs, m.Key(term.Key{Kind: term.KeyLeft}))
	if m.Cwd() != "." || selectedName(m) != "app" {
		t.Errorf("back: cwd %q cursor %q", m.Cwd(), selectedName(m))
	}
}

func TestFilterNarrowsAndEscClears(t *testing.T) {
	m, _ := started(t)
	m.Key(key('/'))
	m.Key(key('r'))
	m.Key(key('e'))
	if selectedName(m) != "README.md" {
		t.Errorf("filtered cursor on %q", selectedName(m))
	}
	m.Key(term.Key{Kind: term.KeyEsc})
	if m.filter != "" || m.filtering {
		t.Errorf("Esc did not clear the filter: %q %v", m.filter, m.filtering)
	}
}

func TestLoadingTickNamesTheWaitAndFirstFailureQuits(t *testing.T) {
	clock := t0
	m := New("srv:/var/www", func() time.Time { return clock })
	m.Start(".")
	clock = clock.Add(2 * time.Second)
	m.Tick()
	if !strings.Contains(m.status, "connecting to srv") || !strings.Contains(m.status, "2 s") {
		t.Errorf("tick status %q", m.status)
	}
	cmds := m.Loaded(".", Dir{}, &DirErr{Kind: "denied", Text: "cannot read . (owner root, you are alex)"})
	if !m.Done() || len(cmds) != 1 || cmds[0].Op != "quit" {
		t.Errorf("first failure did not quit")
	}
	if m.Err() == nil || !strings.Contains(m.Err().Error(), "cannot read") {
		t.Errorf("Err() = %v", m.Err())
	}
}

func TestGoneFolderReloadsParent(t *testing.T) {
	m, dirs := started(t)
	answer(m, dirs, m.Key(term.Key{Kind: term.KeyEnter}))
	delete(dirs, "app")
	m.loading = true
	m.target = "app"
	answer(m, dirs, m.Loaded("app", Dir{}, &DirErr{Kind: "not-folder", Text: "x"}))
	if m.Cwd() != "." || !strings.Contains(m.status, "reloaded .") {
		t.Errorf("cwd %q status %q", m.Cwd(), m.status)
	}
}

func TestFrameSizes(t *testing.T) {
	m, _ := started(t)
	lines := m.Frame(60, 12)
	if len(lines) != 12 {
		t.Fatalf("frame has %d lines, want 12", len(lines))
	}
	var body strings.Builder
	for _, l := range lines {
		body.WriteString(l.Text + "\n")
	}
	for _, want := range []string{"download this folder", "app/", "README.md", "Enter open"} {
		if !strings.Contains(body.String(), want) {
			t.Errorf("frame lacks %q:\n%s", want, body.String())
		}
	}
	small := m.Frame(19, 5)
	if len(small) != 1 || !strings.Contains(small[0].Text, "terminal too small") {
		t.Errorf("small frame %+v", small)
	}
}

type countLister struct {
	dirs  map[string]Dir
	calls int
}

func (c *countLister) List(_ context.Context, dir string) (Dir, error) {
	c.calls++
	if d, ok := c.dirs[dir]; ok {
		return d, nil
	}
	return Dir{}, &DirErr{Kind: "not-folder", Text: "gone"}
}

func TestRunSyncOpensAndQuits(t *testing.T) {
	lister := &countLister{dirs: fixture()}
	keys := []term.Key{{Kind: term.KeyEnter}, key('D')}
	res, err := Run(context.Background(), Deps{
		Keys:   &scriptKeys{keys: keys},
		Screen: &term.PlainScreen{W: &strings.Builder{}, Cols: 60, Rows: 12},
		Lister: lister,
		Remote: "srv:/var/www",
		Start:  ".",
		Now:    time.Now,
		Sync:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Choice == nil || res.Choice.Path != "app" {
		t.Errorf("choice %+v", res.Choice)
	}
	if lister.calls != 2 {
		t.Errorf("lister called %d times, want 2 (root, app)", lister.calls)
	}
}

type scriptKeys struct {
	keys []term.Key
}

func (s *scriptKeys) Next(time.Duration) (term.Key, error) {
	if len(s.keys) == 0 {
		return term.Key{}, errors.New("end")
	}
	k := s.keys[0]
	s.keys = s.keys[1:]
	return k, nil
}
