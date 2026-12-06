package tests

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// twoProjects makes two project folders, alpha and beta, that share one HOME (one registry). Both have a poll-mode
// watch config with short timings and a cleanup that stops whatever they started.
func twoProjects(t *testing.T) (sandbox, sandbox) {
	t.Helper()
	base := t.TempDir()
	home := filepath.Join(base, "home")
	mk := func(name string) sandbox {
		s := sandbox{home: home, proj: filepath.Join(base, name), remote: filepath.Join(base, name+"-remote")}
		for _, d := range []string{home, s.proj, s.remote} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		s.initProject(t)
		setWatchConfig(t, s, map[string]any{"mode": "poll", "quietMs": 300, "maxWaitMs": 2000, "pollMs": 100})
		stopWatchOnCleanup(t, s)
		return s
	}
	return mk("alpha"), mk("beta")
}

type psJSON struct {
	Projects []struct {
		Name  string `json:"name"`
		State string `json:"state"`
		PID   int    `json:"pid"`
	} `json:"projects"`
	Summary struct {
		Total   int `json:"total"`
		Running int `json:"running"`
		Stopped int `json:"stopped"`
	} `json:"summary"`
}

func parsePs(t *testing.T, out string) psJSON {
	t.Helper()
	var doc psJSON
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("ps --json is not valid JSON: %v\n%s", err, out)
	}
	return doc
}

// TestPsShowsTwoProjectsRunningAtOnce: start in two folders; ps and ps --json list both with their own pid; stop in
// one folder leaves the other running.
func TestPsShowsTwoProjectsRunningAtOnce(t *testing.T) {
	a, b := twoProjects(t)
	ra := runEnv(t, a, a.proj, nil, "start")
	expectCode(t, ra, 0)
	rb := runEnv(t, b, b.proj, nil, "start")
	expectCode(t, rb, 0)
	pidA, pidB := pidOf(t, ra.out), pidOf(t, rb.out)
	if pidA == pidB {
		t.Fatalf("both projects report pid %d", pidA)
	}

	table := runEnv(t, a, a.proj, nil, "ps")
	expectCode(t, table, 0)
	var rowA, rowB string
	for _, line := range strings.Split(table.out, "\n") {
		switch {
		case strings.HasPrefix(line, "alpha "):
			rowA = line
		case strings.HasPrefix(line, "beta "):
			rowB = line
		}
	}
	if !strings.Contains(rowA, "running") || !strings.Contains(rowB, "running") {
		t.Fatalf("ps rows: %q / %q\n%s", rowA, rowB, table.out)
	}
	if !strings.Contains(table.out, "2 projects: 2 running") {
		t.Fatalf("footer missing:\n%s", table.out)
	}

	doc := parsePs(t, runEnv(t, a, a.proj, nil, "ps", "--json").out)
	if doc.Summary.Total != 2 || doc.Summary.Running != 2 || len(doc.Projects) != 2 {
		t.Fatalf("summary %+v, projects %+v", doc.Summary, doc.Projects)
	}
	pids := map[string]int{}
	for _, p := range doc.Projects {
		if p.State != "running" {
			t.Fatalf("%s is %s, want running", p.Name, p.State)
		}
		pids[p.Name] = p.PID
	}
	if pids["alpha"] != pidA || pids["beta"] != pidB {
		t.Fatalf("pids in ps --json %v, started pids alpha %d beta %d", pids, pidA, pidB)
	}

	writeAt(t, filepath.Join(a.proj, "only-alpha.txt"), "a")
	writeAt(t, filepath.Join(b.proj, "only-beta.txt"), "b")
	eventually(t, 20*time.Second, "alpha's file reaches alpha's remote", func() bool {
		return fileText(filepath.Join(a.remote, "only-alpha.txt")) == "a"
	}, func() string { return "" })
	eventually(t, 20*time.Second, "beta's file reaches beta's remote", func() bool {
		return fileText(filepath.Join(b.remote, "only-beta.txt")) == "b"
	}, func() string { return "" })
	if exists(filepath.Join(b.remote, "only-alpha.txt")) || exists(filepath.Join(a.remote, "only-beta.txt")) {
		t.Fatal("a project sent its files to the other project's remote")
	}

	expectCode(t, runEnv(t, a, a.proj, nil, "stop"), 0)
	after := parsePs(t, runEnv(t, b, b.proj, nil, "ps", "--json").out)
	if after.Summary.Running != 1 || after.Summary.Stopped != 1 {
		t.Fatalf("after stop in alpha: %+v", after.Summary)
	}
	for _, p := range after.Projects {
		want := map[string]string{"alpha": "stopped", "beta": "running"}[p.Name]
		if p.State != want {
			t.Fatalf("%s is %s, want %s", p.Name, p.State, want)
		}
	}
	eventually(t, 10*time.Second, "the alpha watch ends", func() bool { return !processAlive(pidA) }, func() string { return "" })
	if !processAlive(pidB) {
		t.Fatal("the beta watch was stopped together with alpha")
	}
}

func TestPsPruneDropsOnlyMissingFolders(t *testing.T) {
	s := newSandbox(t)
	s.initProject(t)
	base := filepath.Dir(s.proj)
	if err := os.RemoveAll(s.proj); err != nil {
		t.Fatal(err)
	}
	before := parsePs(t, s.run(t, base, "ps", "--json").out)
	if len(before.Projects) != 1 || before.Projects[0].State != "missing" {
		t.Fatalf("before prune: %+v", before.Projects)
	}
	pr := s.run(t, base, "ps", "--prune")
	if pr.code != 0 || !strings.Contains(pr.out, "removed 1 missing project(s)") {
		t.Fatalf("ps --prune: code %d out %q err %q", pr.code, pr.out, pr.err)
	}
	after := parsePs(t, s.run(t, base, "ps", "--json").out)
	if len(after.Projects) != 0 {
		t.Fatalf("after prune: %+v", after.Projects)
	}
}
