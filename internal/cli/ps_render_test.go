package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"sftpx/internal/proj"
)

func TestPsTableRendersColumnsAndCells(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	recent := now.Add(-2 * time.Minute).Format(time.RFC3339)
	infos := []proj.Info{
		{Name: "alpha", State: "running", Mode: "poll", Remote: "srv:/srv/alpha", LastSync: recent, Issues: []string{}},
		{Name: "beta-long-name", State: "starting", StateNote: "list, 12", Mode: "events", ModeReason: "probe: x"},
		{Name: "gamma", State: "stopped"},
		{Name: "delta", State: "running", Mode: "poll", ModeReason: "probe: no create event in 5 s", Issues: []string{"1 conflict", "held deletes"}},
	}
	var buf bytes.Buffer
	printPsTable(&buf, infos, now)
	if strings.Contains(buf.String(), "\x1b[") {
		t.Fatalf("colour codes in a table that is not written to a terminal:\n%s", buf.String())
	}
	lines := strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
	if len(lines) != 5 {
		t.Fatalf("want a header and 4 rows, got %d lines:\n%s", len(lines), buf.String())
	}
	for _, want := range []string{"PROJECT", "STATE", "MODE", "REMOTE", "LAST SYNC", "ISSUES"} {
		if !strings.Contains(lines[0], want) {
			t.Fatalf("header lacks %q: %q", want, lines[0])
		}
	}
	col := strings.Index(lines[0], "STATE")
	wantStates := []string{"running", "starting (list, 12)", "stopped", "running"}
	for i, want := range wantStates {
		if got := lines[i+1][col:]; !strings.HasPrefix(got, want) {
			t.Fatalf("row %d: STATE column at %d is %q, want %q\n%s", i, col, got, want, buf.String())
		}
	}
	if f := strings.Fields(lines[1]); len(f) < 6 || f[2] != "poll" || f[3] != "srv:/srv/alpha" || f[len(f)-1] != "-" {
		t.Fatalf("alpha row %q", lines[1])
	}
	if !strings.Contains(lines[2], "events !") {
		t.Fatalf("beta row shows no fallback mark: %q", lines[2])
	}
	if got := strings.Join(strings.Fields(lines[3]), " "); got != "gamma stopped - - - -" {
		t.Fatalf("stopped row %q, want dashes for mode, remote, last sync and issues", lines[3])
	}
	if !strings.Contains(lines[4], "poll !") {
		t.Fatalf("delta row shows no fallback mark: %q", lines[4])
	}
	if !strings.HasSuffix(lines[4], "1 conflict, held deletes") {
		t.Fatalf("delta issues %q", lines[4])
	}
}

func TestPsStateIsColouredOnTerminal(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	infos := []proj.Info{
		{Name: "alpha", State: "running", Mode: "poll"},
		{Name: "beta", State: "stopped"},
		{Name: "gamma", State: "starting", StateNote: "list"},
		{Name: "delta", State: "problem", Issues: []string{"x"}},
	}
	var buf bytes.Buffer
	writePsTable(&buf, infos, now, true)
	lines := strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
	col := strings.Index(lines[0], "STATE")
	wantStates := []string{"\x1b[32mrunning\x1b[0m", "\x1b[90mstopped\x1b[0m", "\x1b[33mstarting (list)\x1b[0m", "\x1b[31mproblem\x1b[0m"}
	for i, want := range wantStates {
		if got := lines[i+1][col:]; !strings.HasPrefix(got, want) {
			t.Fatalf("row %d: STATE cell %q, want %q\n%s", i, got, want, buf.String())
		}
	}
}

func TestPsSummaryText(t *testing.T) {
	cases := []struct {
		c    proj.Counts
		want string
	}{
		{proj.Counts{}, "0 projects"},
		{proj.Counts{Total: 1, Running: 1}, "1 project: 1 running"},
		{proj.Counts{Total: 4, Running: 2, Stopped: 1, Starting: 1}, "4 projects: 2 running, 1 stopped, 1 starting"},
		{proj.Counts{Total: 2, Problem: 1, Missing: 1}, "2 projects: 1 problem, 1 missing"},
	}
	for _, c := range cases {
		if got := summaryText(c.c); got != c.want {
			t.Errorf("summaryText(%+v) = %q, want %q", c.c, got, c.want)
		}
	}
}

func TestPsJSONEmptyValuesAndFields(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	raw, err := json.Marshal(psDocumentOf(nil, now))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"projects":[]`) {
		t.Fatalf("an empty list must be [] not null: %s", raw)
	}
	if !strings.Contains(string(raw), `"summary":{"total":0,"running":0,"stopped":0,"problem":0,"missing":0,"starting":0}`) {
		t.Fatalf("empty summary: %s", raw)
	}

	infos := []proj.Info{
		{Name: "a", Path: "/p/a", State: "running", Mode: "poll", LastSync: now.Add(-time.Minute).Format(time.RFC3339),
			Conflicts: []string{}, Problems: nil, Issues: []string{}},
		{Name: "b", Path: "/p/b", State: "missing", Issues: []string{"folder not found"}},
	}
	raw, err = json.Marshal(psDocumentOf(infos, now))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Projects []map[string]any `json:"projects"`
		Summary  map[string]int   `json:"summary"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Summary["total"] != 2 || doc.Summary["running"] != 1 || doc.Summary["missing"] != 1 {
		t.Fatalf("summary %v", doc.Summary)
	}
	first := doc.Projects[0]
	if first["name"] != "a" || first["state"] != "running" || first["lastSyncAgo"] == "" {
		t.Fatalf("first project %v", first)
	}
	if first["issues"] == nil {
		t.Fatalf("issues of a running project is null: %v", first)
	}
	if second := doc.Projects[1]; second["lastSyncAgo"] != "" {
		t.Fatalf("a project that never synced has lastSyncAgo %v", second["lastSyncAgo"])
	}
}
