package browse

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"
	"unicode"

	"sftpx/internal/term"
)

type Entry struct {
	Name     string
	Kind     byte
	Size     int64
	Mtime    float64
	Owner    string
	Writable bool
	Ignored  bool
}

type Dir struct {
	Path      string
	Entries   []Entry
	Owner     string
	Writable  bool
	Truncated bool
	User      string
}

// Choice: Path is project-relative with "/" separators; "." is the whole remote folder.
type Choice struct {
	Path  string
	IsDir bool
}

type Lister interface {
	List(ctx context.Context, dir string) (Dir, error)
}

// DirErr is a refusal or a failure in words the picker shows. Kind: not-folder, is-file, denied, link, outside,
// missing-root, failed.
type DirErr struct {
	Kind string
	Text string
}

func (e *DirErr) Error() string {
	return e.Text
}

type Cmd struct {
	Op  string // list, cancel, quit, choose
	Dir string
}

type rowKind uint8

const (
	rowUp rowKind = iota
	rowAction
	rowEntry
)

type row struct {
	kind rowKind
	idx  int
}

type Model struct {
	remote     string
	cfgFile    string
	now        func() time.Time
	cwd        string
	cur        Dir
	haveCur    bool
	target     string
	loading    bool
	loadStart  time.Time
	cache      map[string]Dir
	remembered map[string]string
	note       string
	cursor     int
	top        int
	body       int
	filter     string
	filtering  bool
	status     string
	warn       bool
	hint       string
	ascii      bool
	choice     *Choice
	err        error
	quit       bool
}

func New(remote string, now func() time.Time) *Model {
	return &Model{
		remote:     remote,
		now:        now,
		cwd:        ".",
		cache:      map[string]Dir{},
		remembered: map[string]string{},
		body:       10,
	}
}

func (m *Model) SetConfigFile(name string) {
	m.cfgFile = name
}

// SetHint sets the text shown on the status line until the first key arrives.
func (m *Model) SetHint(text string) {
	m.hint = text
}

// SetASCII makes the picker use "~" for cut names, for a console that cannot show UTF-8.
func (m *Model) SetASCII(ascii bool) {
	m.ascii = ascii
}

func (m *Model) Choice() *Choice { return m.choice }
func (m *Model) Cwd() string     { return m.cwd }
func (m *Model) Err() error      { return m.err }
func (m *Model) Done() bool      { return m.quit }

// Start returns the first list command for the start folder.
func (m *Model) Start(start string) []Cmd {
	return m.begin(start, false)
}

func (m *Model) host() string {
	if h, _, ok := strings.Cut(m.remote, ":"); ok {
		return h
	}
	return m.remote
}

func (m *Model) loadingText(elapsed time.Duration) string {
	tail := ""
	if elapsed >= time.Second {
		tail = fmt.Sprintf(" %d s (Esc cancels)", int(elapsed.Seconds()))
	}
	if !m.haveCur {
		return "connecting to " + m.host() + " ..." + tail
	}
	return "loading " + m.target + " ..." + tail
}

// Tick is called when no key arrived for a while; it updates the running time of a slow load.
func (m *Model) Tick() []Cmd {
	if m.loading && m.now().Sub(m.loadStart) >= time.Second {
		m.status = m.loadingText(m.now().Sub(m.loadStart))
		m.warn = false
	}
	return nil
}

func (m *Model) begin(p string, reload bool) []Cmd {
	m.note = ""
	if c, ok := m.cache[p]; ok && !reload {
		m.showCached(p, c)
		return nil
	}
	m.loading = true
	m.target = p
	m.loadStart = m.now()
	m.status = m.loadingText(0)
	m.warn = false
	return []Cmd{{Op: "list", Dir: p}}
}

func (m *Model) showCached(p string, c Dir) {
	m.cwd = p
	m.cur = c
	m.haveCur = true
	m.loading = false
	m.status = ""
	m.warn = false
	m.placeCursor(m.remembered[p])
}

// Loaded is the answer of a list command. An answer for a folder that is no longer wanted is ignored.
func (m *Model) Loaded(dir string, d Dir, err error) []Cmd {
	if !m.loading || dir != m.target {
		return nil
	}
	m.loading = false
	if err == nil {
		m.cache[dir] = d
		m.cwd = dir
		m.cur = d
		m.haveCur = true
		m.status, m.warn = m.note, m.note != ""
		m.note = ""
		m.placeCursor(m.remembered[dir])
		return nil
	}
	if !m.haveCur {
		m.err = err
		m.quit = true
		return []Cmd{{Op: "quit"}}
	}
	var de *DirErr
	if !errors.As(err, &de) {
		m.status, m.warn = err.Error()+"; press r to try again", true
		return nil
	}
	switch de.Kind {
	case "not-folder", "is-file":
		parent := path.Dir(dir)
		m.remembered[parent] = path.Base(dir)
		delete(m.cache, parent)
		cmds := m.begin(parent, true)
		m.note = fmt.Sprintf("%s is gone or is not a folder on the server; reloaded %s", path.Base(dir), parent)
		m.status, m.warn = m.note, true
		return cmds
	case "denied", "link", "outside":
		m.status, m.warn = de.Text, true
	default:
		m.status, m.warn = de.Text+"; press r to try again", true
	}
	return nil
}

func (m *Model) Key(k term.Key) []Cmd {
	m.hint = ""
	if m.quit {
		return nil
	}
	if m.loading {
		return m.loadingKey(k)
	}
	if m.filtering {
		return m.filterKey(k)
	}
	return m.navKey(k)
}

func (m *Model) loadingKey(k term.Key) []Cmd {
	switch {
	case k.Kind == term.KeyEsc, k.Kind == term.KeyCtrlC, k.Kind == term.KeyCtrlD, k.Kind == term.KeyRune && k.Rune == 'q':
		m.loading = false
		if !m.haveCur {
			return m.quitNow()
		}
		m.status, m.warn = "cancelled", false
		return []Cmd{{Op: "cancel"}}
	}
	return nil
}

func (m *Model) navKey(k term.Key) []Cmd {
	switch k.Kind {
	case term.KeyUp:
		m.move(-1)
	case term.KeyDown:
		m.move(1)
	case term.KeyPgUp:
		m.move(-(m.body - 1))
	case term.KeyPgDn:
		m.move(m.body - 1)
	case term.KeyHome:
		m.cursor = 0
	case term.KeyEnd:
		m.cursor = len(m.rows()) - 1
	case term.KeyEnter, term.KeyRight:
		return m.activate()
	case term.KeyLeft, term.KeyBackspace:
		return m.up()
	case term.KeyEsc:
		if m.filter != "" {
			m.filter = ""
			m.clamp()
			return nil
		}
		return m.quitNow()
	case term.KeyCtrlC, term.KeyCtrlD:
		return m.quitNow()
	case term.KeyRune:
		return m.runeKey(k.Rune)
	}
	return nil
}

func (m *Model) runeKey(r rune) []Cmd {
	switch r {
	case 'j':
		m.move(1)
	case 'k':
		m.move(-1)
	case 'h':
		return m.up()
	case 'l':
		return m.activate()
	case 'g':
		m.cursor = 0
	case 'G':
		m.cursor = len(m.rows()) - 1
	case 'd':
		return m.chooseHighlighted()
	case 'D':
		return m.chooseCwd()
	case 'r':
		m.remember()
		m.filter, m.filtering = "", false
		return m.begin(m.cwd, true)
	case 'q':
		return m.quitNow()
	case '/':
		m.filtering, m.filter = true, ""
		m.placeCursor("")
	default:
		if unicode.IsPrint(r) {
			m.filtering, m.filter = true, string(r)
			m.placeCursor("")
		}
	}
	return nil
}

func (m *Model) filterKey(k term.Key) []Cmd {
	switch k.Kind {
	case term.KeyRune:
		m.filter += string(k.Rune)
		m.placeCursor("")
	case term.KeyBackspace:
		rs := []rune(m.filter)
		if len(rs) > 0 {
			m.filter = string(rs[:len(rs)-1])
		}
		if m.filter == "" {
			m.filtering = false
		}
		m.placeCursor("")
	case term.KeyCtrlU:
		m.filter = ""
		m.placeCursor("")
	case term.KeyEsc:
		m.filter, m.filtering = "", false
		m.clamp()
	case term.KeyUp:
		m.move(-1)
	case term.KeyDown:
		m.move(1)
	case term.KeyPgUp:
		m.move(-(m.body - 1))
	case term.KeyPgDn:
		m.move(m.body - 1)
	case term.KeyEnter:
		if e, ok := m.selectedEntry(); ok && e.Kind == 'd' && !e.Ignored {
			return m.openChild(e.Name)
		}
		m.filtering = false
		return m.activate()
	case term.KeyCtrlC, term.KeyCtrlD:
		return m.quitNow()
	}
	return nil
}

func (m *Model) quitNow() []Cmd {
	m.quit = true
	return []Cmd{{Op: "quit"}}
}

func (m *Model) choose(c Choice) []Cmd {
	m.choice = &c
	m.quit = true
	return []Cmd{{Op: "choose"}}
}

func (m *Model) chooseCwd() []Cmd {
	return m.choose(Choice{Path: m.cwd, IsDir: true})
}

func (m *Model) chooseHighlighted() []Cmd {
	r := m.selected()
	if r.kind != rowEntry {
		return m.chooseCwd()
	}
	e := m.cur.Entries[r.idx]
	if msg, ok := m.blocked(e); ok {
		m.status, m.warn = msg, false
		return nil
	}
	return m.choose(Choice{Path: m.join(e.Name), IsDir: e.Kind == 'd'})
}

func (m *Model) activate() []Cmd {
	r := m.selected()
	switch r.kind {
	case rowUp:
		return m.up()
	case rowAction:
		return m.chooseCwd()
	}
	e := m.cur.Entries[r.idx]
	if e.Kind == 'd' && !e.Ignored {
		return m.openChild(e.Name)
	}
	if msg, ok := m.refusal(e); ok {
		m.status, m.warn = msg, false
	}
	return nil
}

// blocked gives the status text for an entry that the picker never chooses.
func (m *Model) blocked(e Entry) (string, bool) {
	switch {
	case e.Ignored:
		return fmt.Sprintf(`%s is ignored by "ignore" in %s: it is never downloaded`, e.Name, m.cfgFile), true
	case e.Kind == 'l':
		return fmt.Sprintf("%s is a symbolic link: sftpx does not follow or download links", e.Name), true
	}
	return "", false
}

// refusal gives the status text for Enter on an entry that is not opened.
func (m *Model) refusal(e Entry) (string, bool) {
	if msg, ok := m.blocked(e); ok {
		return msg, true
	}
	if e.Kind == 'f' {
		return fmt.Sprintf("%s is a file: press d to download it", e.Name), true
	}
	return "", false
}

func (m *Model) openChild(name string) []Cmd {
	m.remember()
	m.remembered[m.cwd] = name
	m.filter, m.filtering = "", false
	return m.begin(m.join(name), false)
}

func (m *Model) up() []Cmd {
	if m.cwd == "." {
		m.status, m.warn = "at the top: browse never goes above "+m.remote, false
		return nil
	}
	parent := path.Dir(m.cwd)
	m.remembered[parent] = path.Base(m.cwd)
	m.filter, m.filtering = "", false
	return m.begin(parent, false)
}

func (m *Model) join(name string) string {
	if m.cwd == "." {
		return name
	}
	return m.cwd + "/" + name
}

func (m *Model) remember() {
	if r := m.selected(); r.kind == rowEntry {
		m.remembered[m.cwd] = m.cur.Entries[r.idx].Name
	}
}

func (m *Model) match(name string) bool {
	return m.filter == "" || strings.Contains(strings.ToLower(name), strings.ToLower(m.filter))
}

func (m *Model) rows() []row {
	var rs []row
	if m.cwd != "." {
		rs = append(rs, row{kind: rowUp})
	}
	rs = append(rs, row{kind: rowAction})
	for i, e := range m.cur.Entries {
		if m.match(e.Name) {
			rs = append(rs, row{kind: rowEntry, idx: i})
		}
	}
	return rs
}

func (m *Model) selected() row {
	rs := m.rows()
	m.clampIn(rs)
	return rs[m.cursor]
}

func (m *Model) selectedEntry() (Entry, bool) {
	if r := m.selected(); r.kind == rowEntry {
		return m.cur.Entries[r.idx], true
	}
	return Entry{}, false
}

func (m *Model) clamp() {
	m.clampIn(m.rows())
}

func (m *Model) clampIn(rs []row) {
	if m.cursor >= len(rs) {
		m.cursor = len(rs) - 1
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
}

func (m *Model) move(delta int) {
	m.cursor += delta
	m.clamp()
}

// placeCursor selects the entry called name when it is shown, else the first entry, else the action row.
func (m *Model) placeCursor(name string) {
	first, action := -1, -1
	for i, r := range m.rows() {
		switch r.kind {
		case rowAction:
			action = i
		case rowEntry:
			if name != "" && m.cur.Entries[r.idx].Name == name {
				m.cursor = i
				return
			}
			if first < 0 {
				first = i
			}
		}
	}
	if first >= 0 {
		m.cursor = first
	} else {
		m.cursor = action
	}
}
