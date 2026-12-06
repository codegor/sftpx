package cli

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"sftpx/internal/proj"
	"sftpx/internal/registry"
)

// pruneable: only a folder that is really gone. On windows a missing drive or an unreachable share also gives
// fs.ErrNotExist, so the nearest existing parent must be a folder that answers.
func pruneable(in proj.Info) bool {
	if in.State != "missing" {
		return false
	}
	if _, err := os.Stat(in.Path); !errors.Is(err, fs.ErrNotExist) {
		return false
	}
	for dir := filepath.Dir(in.Path); ; dir = filepath.Dir(dir) {
		fi, err := os.Stat(dir)
		if err == nil {
			return fi.IsDir()
		}
		if !errors.Is(err, fs.ErrNotExist) || filepath.Dir(dir) == dir {
			return false
		}
	}
}

// psProject is one entry of `ps --json`: the Info fields without the log tail, plus the age of the last sync.
type psProject struct {
	proj.Info
	LastSyncAgo string `json:"lastSyncAgo"`
}

type psSummary struct {
	Total    int `json:"total"`
	Running  int `json:"running"`
	Stopped  int `json:"stopped"`
	Problem  int `json:"problem"`
	Missing  int `json:"missing"`
	Starting int `json:"starting"`
}

type psDocument struct {
	Projects []psProject `json:"projects"`
	Summary  psSummary   `json:"summary"`
}

func (e *env) cmdPs(args []string) (int, error) {
	fs := newFlags("ps")
	asJSON := fs.Bool("json", false, "")
	prune := fs.Bool("prune", false, "")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return e.argErr("ps", fs, args, err)
	}
	if len(pos) > 0 {
		return 2, errors.New("ps takes no path (see: sftpx ps --help)")
	}
	list, err := registry.List()
	if err != nil {
		return 1, err
	}
	now := time.Now()
	infos := inspectAll(list, now)
	if *prune {
		kept := infos[:0:0]
		removed := 0
		for _, in := range infos {
			if !pruneable(in) {
				kept = append(kept, in)
				continue
			}
			if err := registry.Remove(in.Path); err != nil {
				return 1, err
			}
			removed++
		}
		if !*asJSON {
			fmt.Fprintf(e.stdout, "removed %d missing project(s) from the list\n", removed)
		}
		infos = kept
	}
	if *asJSON {
		return 0, writeJSON(e.stdout, psDocumentOf(infos, now))
	}
	if len(infos) == 0 {
		fmt.Fprintln(e.stdout, `no projects yet: run "sftpx init" in a project folder`)
		return 0, nil
	}
	printPsTable(e.stdout, infos, now)
	fmt.Fprintln(e.stdout, summaryText(proj.Summarise(infos)))
	return 0, nil
}

// inspectAll reads every registry entry and sorts the result by name, then path (the order of ps and ui).
func inspectAll(list []registry.Project, now time.Time) []proj.Info {
	infos := make([]proj.Info, 0, len(list))
	for _, p := range list {
		infos = append(infos, proj.Inspect(p, now, false))
	}
	sort.SliceStable(infos, func(i, j int) bool {
		if infos[i].Name != infos[j].Name {
			return infos[i].Name < infos[j].Name
		}
		return infos[i].Path < infos[j].Path
	})
	return infos
}

func psDocumentOf(infos []proj.Info, now time.Time) psDocument {
	doc := psDocument{Projects: []psProject{}}
	for _, in := range infos {
		ago := ""
		if t, err := time.Parse(time.RFC3339, in.LastSync); err == nil {
			ago = agoText(now, t)
		}
		doc.Projects = append(doc.Projects, psProject{Info: in, LastSyncAgo: ago})
	}
	c := proj.Summarise(infos)
	doc.Summary = psSummary{Total: c.Total, Running: c.Running, Stopped: c.Stopped, Problem: c.Problem, Missing: c.Missing, Starting: c.Starting}
	return doc
}

func printPsTable(w io.Writer, infos []proj.Info, now time.Time) {
	writePsTable(w, infos, now, colorOn(w))
}

func writePsTable(w io.Writer, infos []proj.Info, now time.Time, color bool) {
	heads := []string{"PROJECT", "STATE", "MODE", "REMOTE", "LAST SYNC", "ISSUES"}
	rows := make([][]string, 0, len(infos))
	for _, in := range infos {
		rows = append(rows, []string{in.Name, stateCell(in), modeCell(in), dash(in.Remote), syncCell(in, now), issuesCell(in)})
	}
	var codeOf func(int) string
	if color {
		codeOf = func(i int) string { return psStateCode(infos[i].State) }
	}
	renderColumns(w, heads, rows, 1, codeOf)
}

// psStateCode: running green, stopped grey, starting yellow, problem and missing red (design 7.4).
func psStateCode(st string) string {
	switch st {
	case "running":
		return "32"
	case "stopped":
		return "90"
	case "starting":
		return "33"
	case "problem", "missing":
		return "31"
	}
	return ""
}

func stateCell(in proj.Info) string {
	if in.State == "starting" && in.StateNote != "" {
		return "starting (" + in.StateNote + ")"
	}
	return in.State
}

func modeCell(in proj.Info) string {
	if in.State != "running" && in.State != "starting" || in.Mode == "" {
		return "-"
	}
	if in.ModeReason != "" {
		return in.Mode + " !"
	}
	return in.Mode
}

func syncCell(in proj.Info, now time.Time) string {
	if t, err := time.Parse(time.RFC3339, in.LastSync); err == nil {
		return agoText(now, t)
	}
	return "-"
}

func issuesCell(in proj.Info) string {
	if len(in.Issues) == 0 {
		return "-"
	}
	return strings.Join(in.Issues, ", ")
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// summaryText is the last line of ps: "3 projects: 2 running, 1 stopped" (zero parts are left out).
func summaryText(c proj.Counts) string {
	if c.Total == 0 {
		return "0 projects"
	}
	var parts []string
	for _, p := range []struct {
		n    int
		word string
	}{{c.Running, "running"}, {c.Stopped, "stopped"}, {c.Starting, "starting"}, {c.Problem, "problem"}, {c.Missing, "missing"}} {
		if p.n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", p.n, p.word))
		}
	}
	word := "projects"
	if c.Total == 1 {
		word = "project"
	}
	return fmt.Sprintf("%d %s: %s", c.Total, word, strings.Join(parts, ", "))
}
