package traymodel

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"sftpx/internal/proj"
)

type ActionKind int

const (
	ActNone ActionKind = iota
	ActStart
	ActStop
	ActOpenLog
	ActStartAll
	ActStopAll
	ActDashboard
	ActExit
)

var actionNames = [...]string{"none", "start", "stop", "open-log", "start-all", "stop-all", "dashboard", "exit"}

func (k ActionKind) String() string {
	if int(k) < len(actionNames) {
		return actionNames[k]
	}
	return "unknown"
}

// Action.Path is the registry path of the project: the key everywhere, so an old menu id never acts on a moved project.
type Action struct {
	Kind ActionKind
	Path string
}

type Item struct {
	ID      int
	Text    string
	Enabled bool
	Sep     bool
	Sub     []Item
	Action  Action
}

type Input struct {
	Infos  []proj.Info
	Now    time.Time
	Busy   map[string]string
	Ago    func(now time.Time, rfc3339 string) string
	HasLog func(path string) bool
	Style  Style
}

type Menu struct {
	Level    Level
	Tooltip  string
	Items    []Item
	StartAll []string
	StopAll  []string
	actions  map[int]Action
}

const (
	IDStartAll  = 1001
	IDStopAll   = 1002
	IDDashboard = 1003
	IDExit      = 1004

	maxRows      = 25
	maxNameRunes = 40
	exitText     = "Exit tray (watches keep running)"
)

func projectStartStopID(i int) int { return 2000 + 2*i }
func projectLogID(i int) int       { return 2001 + 2*i }

// Build turns the project states into the menu (part 6, 3.3 and 3.4).
func Build(in Input) Menu {
	m := Menu{Level: Overall(in.Infos), Tooltip: Tooltip(in.Infos), actions: map[int]Action{}}
	m.StartAll = StartAllTargets(in.Infos)
	m.StopAll = StopAllTargets(in.Infos)
	m.Items = append(m.Items, disabled(in.Style, "SFTP for Claude Code: "+m.Level.Word()), sep())

	shown, hidden := selectRows(in.Infos)
	for _, i := range shown {
		m.Items = append(m.Items, m.row(i, in))
	}
	if hidden > 0 {
		m.Items = append(m.Items, disabled(in.Style, fmt.Sprintf("... and %d more: see the dashboard", hidden)))
	}

	if len(in.Infos) == 0 {
		m.Items = append(m.Items, disabled(in.Style, `no projects yet: run "sftpx init" in a project folder`))
	} else {
		m.Items = append(m.Items, sep(),
			m.global(Item{ID: IDStartAll, Text: fmt.Sprintf("Start all (%d)", len(m.StartAll)), Enabled: len(m.StartAll) > 0, Action: Action{Kind: ActStartAll}}),
			m.global(Item{ID: IDStopAll, Text: fmt.Sprintf("Stop all (%d)", len(m.StopAll)), Enabled: len(m.StopAll) > 0, Action: Action{Kind: ActStopAll}}))
	}
	m.Items = append(m.Items, sep(),
		m.global(Item{ID: IDDashboard, Text: "Open dashboard", Enabled: true, Action: Action{Kind: ActDashboard}}),
		sep(),
		m.global(Item{ID: IDExit, Text: exitText, Enabled: true, Action: Action{Kind: ActExit}}))
	if in.Style == StyleMac {
		m.Items = fitMacItems(m.Items)
	}
	return m
}

func (m *Menu) global(it Item) Item {
	m.register(it)
	return it
}

func (m *Menu) register(it Item) {
	if it.ID != 0 && it.Action.Kind != ActNone {
		m.actions[it.ID] = it.Action
	}
}

// Find returns the action of an id of this menu.
func (m Menu) Find(id int) (Action, bool) {
	a, ok := m.actions[id]
	return a, ok
}

// selectRows picks the rows that fit: with too many projects the problem ones come first. It returns the indexes
// into infos (in list order) and how many projects are left out.
func selectRows(infos []proj.Info) ([]int, int) {
	if len(infos) <= maxRows {
		all := make([]int, len(infos))
		for i := range all {
			all[i] = i
		}
		return all, 0
	}
	ordered := make([]int, 0, len(infos))
	for i := range infos {
		if levelOf(infos[i]) == LevelBad {
			ordered = append(ordered, i)
		}
	}
	for i := range infos {
		if levelOf(infos[i]) != LevelBad {
			ordered = append(ordered, i)
		}
	}
	shown := append([]int(nil), ordered[:maxRows]...)
	sort.Ints(shown)
	return shown, len(infos) - maxRows
}

func (m *Menu) row(i int, in Input) Item {
	info := in.Infos[i]
	state := info.State
	busy, isBusy := in.Busy[info.Path]
	if isBusy {
		state = busy + " ..."
	}
	text := displayName(info.Name, in.Style) + "\t" + state
	if in.Style == StyleMac {
		text = displayName(info.Name, in.Style) + " (" + state + ")"
	}
	return Item{Text: text, Enabled: true, Sub: m.subItems(i, info, busy, isBusy, in)}
}

func (m *Menu) subItems(i int, info proj.Info, busy string, isBusy bool, in Input) []Item {
	if isBusy {
		return []Item{disabled(in.Style, "wait: "+busy+" in progress")}
	}
	if info.State == "missing" {
		return []Item{disabled(in.Style, "folder not found: "+info.Path)}
	}
	logItem := Item{ID: projectLogID(i), Text: "Open log", Enabled: in.HasLog != nil && in.HasLog(info.Path), Action: Action{Kind: ActOpenLog, Path: info.Path}}
	var sub []Item
	switch {
	case info.State == "stopped" && hasIssuePrefix(info, "config error"):
		sub = []Item{logItem}
	case info.State == "stopped":
		sub = []Item{{ID: projectStartStopID(i), Text: "Start", Enabled: true, Action: Action{Kind: ActStart, Path: info.Path}}, logItem}
	default:
		sub = []Item{{ID: projectStartStopID(i), Text: "Stop", Enabled: true, Action: Action{Kind: ActStop, Path: info.Path}}, logItem}
	}
	for _, it := range sub {
		m.register(it)
	}
	sub = append(sub, sep())
	return append(sub, infoLines(info, in)...)
}

func infoLines(info proj.Info, in Input) []Item {
	lines := []Item{disabled(in.Style, info.Remote)}
	last := "-"
	if info.LastSync != "" && in.Ago != nil {
		last = in.Ago(in.Now, info.LastSync)
	}
	lines = append(lines, disabled(in.Style, "last sync "+last))
	if info.State == "starting" {
		lines = append(lines, disabled(in.Style, "starting: "+info.StateNote))
	}
	for _, issue := range info.Issues {
		lines = append(lines, disabled(in.Style, issue))
	}
	return lines
}

func hasIssuePrefix(info proj.Info, prefix string) bool {
	for _, issue := range info.Issues {
		if strings.HasPrefix(issue, prefix) {
			return true
		}
	}
	return false
}

// displayName makes a name fit the menu: control characters become '?', a long name ends with "...".
func displayName(name string, style Style) string {
	runes := []rune(controlSafe(name))
	if len(runes) > maxNameRunes {
		runes = append(runes[:maxNameRunes-3], []rune("...")...)
	}
	return esc(style, string(runes))
}

// esc doubles "&": a single & in a menu text marks a keyboard mnemonic and hides a letter.
func esc(style Style, s string) string {
	if style == StyleMac {
		return controlSafe(s)
	}
	return strings.ReplaceAll(controlSafe(s), "&", "&&")
}

func disabled(style Style, text string) Item {
	return Item{Text: esc(style, text)}
}

func sep() Item {
	return Item{Sep: true}
}

// StartAllTargets: the stopped projects whose config is fine.
func StartAllTargets(infos []proj.Info) []string {
	var out []string
	for _, in := range infos {
		if in.State == "stopped" && !hasIssuePrefix(in, "config error") {
			out = append(out, in.Path)
		}
	}
	return out
}

// StopAllTargets: every project with a watch, starting, or in trouble.
func StopAllTargets(infos []proj.Info) []string {
	var out []string
	for _, in := range infos {
		switch in.State {
		case "running", "starting", "problem":
			out = append(out, in.Path)
		}
	}
	return out
}

// RestartTargets: the stopped projects with a stale lock, left by a reboot, a logoff or a crash. A project the owner
// stopped on purpose has no stale lock, so it is never here.
func RestartTargets(infos []proj.Info) []string {
	var out []string
	for _, in := range infos {
		if in.State == "stopped" && hasIssuePrefix(in, "ended without stopping") && !hasIssuePrefix(in, "config error") {
			out = append(out, in.Path)
		}
	}
	return out
}

// Dump is the test hook of part 6, 3.5: the level, the tooltip and the items as JSON.
func (m Menu) Dump() []byte {
	doc := struct {
		Level   string     `json:"level"`
		Tooltip string     `json:"tooltip"`
		Items   []dumpItem `json:"items"`
	}{Level: m.Level.String(), Tooltip: m.Tooltip, Items: dumpItems(m.Items)}
	b, _ := json.MarshalIndent(doc, "", "  ")
	return b
}

type dumpItem struct {
	ID      int        `json:"id"`
	Text    string     `json:"text"`
	Enabled bool       `json:"enabled"`
	Sep     bool       `json:"sep,omitempty"`
	Action  string     `json:"action,omitempty"`
	Path    string     `json:"path,omitempty"`
	Sub     []dumpItem `json:"sub,omitempty"`
}

func dumpItems(items []Item) []dumpItem {
	out := make([]dumpItem, 0, len(items))
	for _, it := range items {
		d := dumpItem{ID: it.ID, Text: it.Text, Enabled: it.Enabled, Sep: it.Sep, Sub: dumpItems(it.Sub)}
		if it.Action.Kind != ActNone {
			d.Action = it.Action.Kind.String()
			d.Path = it.Action.Path
		}
		if len(d.Sub) == 0 {
			d.Sub = nil
		}
		out = append(out, d)
	}
	return out
}
