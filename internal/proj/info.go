// Package proj is the one place that knows a project's state from the outside: the lock, lock/state.json and the
// log. `start`, `stop`, `ps`, `log`, `ui` and `wait` all read it, so they agree.
package proj

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"sftpx/internal/config"
	"sftpx/internal/registry"
	"sftpx/internal/state"
	"sftpx/internal/transport"
)

const (
	startingStale = 45 * time.Second
	silentAfter   = 30 * time.Second
	logTailLines  = 6
)

// Info is one project as ps and ui show it.
type Info struct {
	Name        string               `json:"name"`
	Path        string               `json:"path"`
	State       string               `json:"state"`
	StateNote   string               `json:"stateNote"`
	Mode        string               `json:"mode"`
	ModeReason  string               `json:"modeReason"`
	Remote      string               `json:"remote"`
	PID         int                  `json:"pid"`
	Connection  string               `json:"connection"`
	LastSync    string               `json:"lastSync"`
	Pending     int                  `json:"pending"`
	HeldDeletes int                  `json:"heldDeletes"`
	Conflicts   []string             `json:"conflicts"`
	Problems    []state.WatchProblem `json:"problems"`
	Issues      []string             `json:"issues"`
	LogTail     []string             `json:"-"`
}

// Inspect reads the state of one registry entry. It never connects and never waits for a retry. The log tail is
// read for every state, including the early returns of inspectState.
func Inspect(e registry.Project, now time.Time, withLog bool) Info {
	in := inspectState(e, now)
	if withLog {
		in.LogTail = TailLog(e.Path, logTailLines)
	}
	return in
}

func inspectState(e registry.Project, now time.Time) Info {
	in := Info{Name: e.Name, Path: e.Path, State: "stopped", Remote: "?",
		Conflicts: []string{}, Problems: []state.WatchProblem{}, Issues: []string{}, LogTail: []string{}}
	if _, err := os.Stat(e.Path); err != nil {
		in.State, in.StateNote = "missing", "folder not found"
		in.Issues = append(in.Issues, "folder not found")
		return in
	}
	cfg, root, _, err := config.Load(e.Path)
	switch {
	case err != nil:
		in.Issues = append(in.Issues, "config error: "+short(err.Error(), 60))
	case !samePath(root, e.Path):
		in.Issues = append(in.Issues, "config error: no config in this folder")
	default:
		in.Remote = transport.DescribeRemote(cfg.Host, cfg.RemotePath)
	}

	pid, ok := state.ReadLock(e.Path)
	if !ok {
		in.LastSync = manifestTime(e.Path)
		return in
	}
	if !state.PidAlive(pid) {
		in.Issues = append(in.Issues, fmt.Sprintf("ended without stopping (pid %d)", pid))
		in.LastSync = manifestTime(e.Path)
		return in
	}
	in.PID = pid
	ws, err := state.ReadWatchState(e.Path)
	if err != nil {
		in.State = "starting"
		in.StateNote = "starting"
		age := lockAge(e.Path, now)
		if age >= startingStale {
			in.State, in.StateNote = "problem", ""
			in.Issues = append(in.Issues, fmt.Sprintf("no state for %d s", int(age/time.Second)))
		}
		return in
	}
	in.Mode = ws.Mode
	in.Connection = ws.Connection
	in.LastSync = ws.LastSync
	in.Pending = ws.Pending
	in.HeldDeletes = ws.HeldDeletes
	in.ModeReason = ws.ModeReason
	in.Problems = append(in.Problems, ws.Problems...)
	in.Conflicts = append(in.Conflicts, state.ListConflicts(e.Path)...)

	in.State = "running"
	updated, perr := time.Parse(time.RFC3339, ws.Updated)
	switch {
	case perr == nil && now.Sub(updated) > silentAfter:
		in.State = "problem"
		in.Issues = append(in.Issues, fmt.Sprintf("silent for %d s", int(now.Sub(updated)/time.Second)))
	case ws.Phase != "":
		in.State, in.StateNote = "starting", phaseNote(ws)
	case ws.Connection == "reconnecting":
		in.State = "problem"
		in.Issues = append(in.Issues, "connection lost: "+ws.ConnectionNote)
	}
	if len(in.Conflicts) > 0 {
		in.Issues = append(in.Issues, countOf(len(in.Conflicts), "conflict"))
	}
	if len(in.Problems) > 0 {
		in.Issues = append(in.Issues, countOf(len(in.Problems), "problem"))
	}
	if in.HeldDeletes > 0 {
		in.Issues = append(in.Issues, fmt.Sprintf("%d delete(s) held", in.HeldDeletes))
	}
	if in.ModeReason != "" {
		in.Issues = append(in.Issues, "events failed: "+in.ModeReason)
	}
	return in
}

func phaseNote(ws state.WatchState) string {
	if ws.PhaseN > 0 {
		return fmt.Sprintf("%s, %d", ws.Phase, ws.PhaseN)
	}
	return ws.Phase
}

func lockAge(root string, now time.Time) time.Duration {
	info, err := os.Stat(state.LockPath(root, "pid"))
	if err != nil {
		return 0
	}
	return now.Sub(info.ModTime())
}

// manifestTime is the time of the last sync that a stopped project remembers (its manifest file), "" when none.
func manifestTime(root string) string {
	info, err := os.Stat(filepath.Join(root, ".sftpx", "manifest"))
	if err != nil {
		return ""
	}
	return info.ModTime().Format(time.RFC3339)
}

func countOf(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", word)
	}
	return fmt.Sprintf("%d %ss", n, word)
}

func short(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func samePath(a, b string) bool {
	if filepath.Separator == '\\' {
		return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

// Counts summarises a list of Info: the numbers of the ps summary line.
type Counts struct {
	Total, Running, Stopped, Problem, Missing, Starting int
}

// Summarise counts the states of the list.
func Summarise(list []Info) Counts {
	var c Counts
	for _, in := range list {
		c.Total++
		switch in.State {
		case "running":
			c.Running++
		case "stopped":
			c.Stopped++
		case "problem":
			c.Problem++
		case "missing":
			c.Missing++
		case "starting":
			c.Starting++
		}
	}
	return c
}
