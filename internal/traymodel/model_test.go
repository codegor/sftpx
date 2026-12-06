package traymodel

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"sftpx/internal/proj"
	"sftpx/internal/state"
)

func running(name string) proj.Info {
	return proj.Info{Name: name, Path: "/p/" + name, State: "running", Remote: "srv:/var/www/" + name,
		Conflicts: []string{}, Problems: []state.WatchProblem{}, Issues: []string{}}
}

func stopped(name string) proj.Info {
	in := running(name)
	in.State = "stopped"
	return in
}

func fakeAgo(now time.Time, rfc3339 string) string {
	return "ago(" + rfc3339 + ")"
}

func TestOverall(t *testing.T) {
	conflict := running("c")
	conflict.Conflicts = []string{"a.txt"}
	problems := running("pr")
	problems.Problems = []state.WatchProblem{{}}
	held := running("h")
	held.HeldDeletes = 1
	poll := running("pl")
	poll.ModeReason = "probe: no create event in 5 s"
	cfgErr := stopped("ce")
	cfgErr.Issues = []string{"config error: bad host"}
	cases := []struct {
		name  string
		infos []proj.Info
		want  Level
	}{
		{"empty", nil, LevelNone},
		{"all running", []proj.Info{running("a"), running("b")}, LevelOK},
		{"one stopped", []proj.Info{running("a"), stopped("b")}, LevelWarn},
		{"starting", []proj.Info{{State: "starting", Issues: []string{}}}, LevelWarn},
		{"missing", []proj.Info{{State: "missing", Issues: []string{}}}, LevelWarn},
		{"poll fallback", []proj.Info{poll}, LevelWarn},
		{"config error", []proj.Info{cfgErr}, LevelWarn},
		{"problem state", []proj.Info{{State: "problem", Issues: []string{}}}, LevelBad},
		{"one conflict", []proj.Info{conflict}, LevelBad},
		{"watch problems", []proj.Info{problems}, LevelBad},
		{"held deletes", []proj.Info{held}, LevelBad},
		{"bad beats warn", []proj.Info{stopped("a"), conflict}, LevelBad},
	}
	for _, c := range cases {
		if got := Overall(c.infos); got != c.want {
			t.Errorf("%s: Overall = %v, want %v", c.name, got, c.want)
		}
		if len(c.infos) == 1 && c.want != LevelNone {
			if got := levelOf(c.infos[0]); got != c.want {
				t.Errorf("%s: levelOf = %v, want %v", c.name, got, c.want)
			}
		}
	}
}

func TestLevelWords(t *testing.T) {
	if LevelOK.String() != "ok" || LevelWarn.String() != "warn" || LevelBad.String() != "bad" || LevelNone.String() != "none" {
		t.Fatal("Level.String changed")
	}
	if LevelNone.Word() != "no projects" || LevelOK.Word() != "all running" || LevelWarn.Word() != "some stopped" || LevelBad.Word() != "problem" {
		t.Fatal("Level.Word changed")
	}
}

func TestTooltipLines(t *testing.T) {
	if got := Tooltip(nil); got != "SFTP for Claude Code\nno projects: run \"sftpx init\" in a project folder" {
		t.Fatalf("empty tooltip:\n%s", got)
	}
	if got := Tooltip([]proj.Info{running("a"), running("b"), stopped("c")}); got != "SFTP for Claude Code\n2 running, 1 stopped" {
		t.Fatalf("tooltip:\n%s", got)
	}
	conflict := running("a")
	conflict.Conflicts = []string{"x"}
	held := stopped("b")
	held.HeldDeletes = 1
	got := Tooltip([]proj.Info{conflict, held})
	want := "SFTP for Claude Code\n1 running, 1 stopped\n1 conflict, 1 delete(s) held"
	if got != want {
		t.Fatalf("tooltip:\n%s\nwant:\n%s", got, want)
	}
}

func TestTooltipCutKeepsLineOne(t *testing.T) {
	many := make([]proj.Info, 0, 400)
	for i := 0; i < 400; i++ {
		in := running(fmt.Sprint("p", i))
		in.Conflicts = []string{"x"}
		in.ModeReason = "poll"
		many = append(many, in)
	}
	got := Tooltip(many)
	if utf16Len(got) > maxTooltipUnits {
		t.Fatalf("tooltip is %d units", utf16Len(got))
	}
	if !strings.HasPrefix(got, "SFTP for Claude Code\n") {
		t.Fatalf("line 1 changed: %q", got)
	}
}

func TestCutUTF16NeverSplitsPair(t *testing.T) {
	got := cutUTF16("😀😀😀😀", 5)
	if got != "😀..." {
		t.Fatalf("cut = %q", got)
	}
	if cutUTF16("short", 10) != "short" {
		t.Fatal("short text changed")
	}
}

func TestBuildFourProjects(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.Local)
	myproject := running("myproject")
	shop := running("shop")
	shop.State = "problem"
	shop.Conflicts = []string{"a.txt"}
	shop.Remote = "srv:/var/www/shop"
	shop.Issues = []string{"1 conflict"}
	blog := stopped("blog")
	blog.Remote = "srv:~/work/blog"
	old := proj.Info{Name: "old", Path: `D:\work\old`, State: "missing", StateNote: "folder not found", Issues: []string{"folder not found"}}
	infos := []proj.Info{myproject, shop, blog, old}
	m := Build(Input{Infos: infos, Now: now, Ago: fakeAgo, HasLog: func(p string) bool { return p != "/p/shop" }})

	if m.Items[0].Text != "SFTP for Claude Code: problem" || m.Items[0].Enabled {
		t.Fatalf("header = %+v", m.Items[0])
	}
	rows := m.Items[2:6]
	if rows[0].Text != "myproject\trunning" || rows[1].Text != "shop\tproblem" || rows[2].Text != "blog\tstopped" || rows[3].Text != "old\tmissing" {
		t.Fatalf("rows = %q %q %q %q", rows[0].Text, rows[1].Text, rows[2].Text, rows[3].Text)
	}
	if rows[0].Sub[0].Text != "Stop" || rows[0].Sub[0].ID != 2000 || rows[0].Sub[1].Text != "Open log" || rows[0].Sub[1].ID != 2001 || !rows[0].Sub[1].Enabled {
		t.Fatalf("myproject submenu = %+v", rows[0].Sub)
	}
	if rows[1].Sub[1].Enabled != false {
		t.Fatal("Open log of shop should be greyed: no log file")
	}
	if rows[2].Sub[0].Text != "Start" || rows[2].Sub[0].ID != 2000+2*2 {
		t.Fatalf("blog submenu = %+v", rows[2].Sub)
	}
	if rows[3].Sub[0].Text != `folder not found: D:\work\old` || len(rows[3].Sub) != 1 {
		t.Fatalf("missing submenu = %+v", rows[3].Sub)
	}
	if rows[1].Sub[len(rows[1].Sub)-1].Text != "1 conflict" {
		t.Fatalf("shop issue line missing: %+v", rows[1].Sub)
	}
	if got := rows[0].Sub[4].Text; got != "last sync -" {
		t.Fatalf("last sync line = %q", got)
	}
	if got := rows[1].Sub[4].Text; got != "last sync -" {
		t.Fatalf("last sync of a project never synced = %q", got)
	}
	if m.Items[len(m.Items)-1].Text != exitText {
		t.Fatalf("exit text = %q", m.Items[len(m.Items)-1].Text)
	}
	if len(m.StartAll) != 1 || m.StartAll[0] != blog.Path {
		t.Fatalf("StartAll = %v", m.StartAll)
	}
	if len(m.StopAll) != 2 {
		t.Fatalf("StopAll = %v", m.StopAll)
	}
}

func TestConfigErrorHasNoStart(t *testing.T) {
	bad := stopped("bad")
	bad.Issues = []string{"config error: bad host"}
	m := Build(Input{Infos: []proj.Info{bad}, Now: time.Now(), HasLog: func(string) bool { return true }})
	row := m.Items[2]
	if len(row.Sub) < 3 || row.Sub[0].Text != "Open log" {
		t.Fatalf("submenu = %+v", row.Sub)
	}
	for _, it := range row.Sub {
		if it.Text == "Start" {
			t.Fatal("Start present for a config error")
		}
	}
	if _, ok := m.Find(2000); ok {
		t.Fatal("Start id is in Find")
	}
}

func TestAmpersandLongAndControlNames(t *testing.T) {
	name := "A&B" + strings.Repeat("x", 60) + "\tz"
	m := Build(Input{Infos: []proj.Info{running(name)}, Now: time.Now(), Ago: fakeAgo, HasLog: func(string) bool { return false }})
	row := m.Items[2].Text
	if !strings.HasPrefix(row, "A&&B") {
		t.Fatalf("ampersand not doubled: %q", row)
	}
	label := strings.Split(row, "\t")[0]
	if n := len([]rune(label)); n > maxNameRunes+1 {
		t.Fatalf("name not shortened: %d runes", n)
	}
	if !strings.HasSuffix(label, "...") {
		t.Fatalf("no ellipsis: %q", label)
	}
	if strings.Contains(row, "\t\t") || strings.Count(row, "\t") != 1 {
		t.Fatalf("control character kept: %q", row)
	}
}

func TestBusyRow(t *testing.T) {
	in := stopped("beta")
	m := Build(Input{Infos: []proj.Info{in}, Now: time.Now(), Busy: map[string]string{in.Path: "starting"}, HasLog: func(string) bool { return true }})
	row := m.Items[2]
	if row.Text != "beta\tstarting ..." {
		t.Fatalf("busy row = %q", row.Text)
	}
	if len(row.Sub) != 1 || row.Sub[0].Text != "wait: starting in progress" || row.Sub[0].Enabled {
		t.Fatalf("busy submenu = %+v", row.Sub)
	}
}

func TestCapAtTwentyFive(t *testing.T) {
	var infos []proj.Info
	for i := 0; i < 30; i++ {
		in := running(fmt.Sprintf("p%02d", i))
		if i == 29 {
			in.State = "problem"
		}
		infos = append(infos, in)
	}
	m := Build(Input{Infos: infos, Now: time.Now(), HasLog: func(string) bool { return false }})
	rows := 0
	foundMore := false
	foundLast := false
	for _, it := range m.Items {
		if strings.HasPrefix(it.Text, "... and 5 more") {
			foundMore = true
		}
		if strings.HasPrefix(it.Text, "p29\t") {
			foundLast = true
		}
		if strings.Contains(it.Text, "\t") {
			rows++
		}
	}
	if rows != 25 || !foundMore || !foundLast {
		t.Fatalf("rows=%d more=%v problemShown=%v", rows, foundMore, foundLast)
	}
	if len(m.StopAll) != 30 || len(m.StartAll) != 0 {
		t.Fatalf("targets over all projects: stop %d start %d", len(m.StopAll), len(m.StartAll))
	}
}

func TestNoProjects(t *testing.T) {
	m := Build(Input{Now: time.Now()})
	if m.Items[0].Text != "SFTP for Claude Code: no projects" {
		t.Fatalf("header = %q", m.Items[0].Text)
	}
	if m.Items[2].Text != `no projects yet: run "sftpx init" in a project folder` {
		t.Fatalf("row = %q", m.Items[2].Text)
	}
	if _, ok := m.Find(IDExit); !ok {
		t.Fatal("Exit missing")
	}
}

func TestIDsAndFind(t *testing.T) {
	var infos []proj.Info
	for i := 0; i < 100; i++ {
		infos = append(infos, stopped(fmt.Sprintf("p%03d", i)))
	}
	m := Build(Input{Infos: infos, Now: time.Now(), HasLog: func(string) bool { return true }})
	seen := map[int]bool{}
	for i := range infos {
		for _, id := range []int{2000 + 2*i, 2001 + 2*i} {
			if seen[id] {
				t.Fatalf("duplicate id %d", id)
			}
			seen[id] = true
		}
	}
	if a, ok := m.Find(2000 + 2*7); !ok || a.Kind != ActStart || a.Path != infos[7].Path {
		t.Fatalf("Find start of row 7 = %+v %v", a, ok)
	}
	if a, ok := m.Find(IDStartAll); !ok || a.Kind != ActStartAll {
		t.Fatal("Start all missing")
	}
	if _, ok := m.Find(9999); ok {
		t.Fatal("unknown id found")
	}
}

func TestTargets(t *testing.T) {
	reboot := stopped("reboot")
	reboot.Issues = []string{"ended without stopping (pid 4242)"}
	clean := stopped("clean")
	badCfg := stopped("badcfg")
	badCfg.Issues = []string{"ended without stopping (pid 1)", "config error: x"}
	gone := proj.Info{Name: "gone", Path: "/gone", State: "missing", Issues: []string{"folder not found"}}
	infos := []proj.Info{reboot, clean, badCfg, gone, running("run")}
	if got := RestartTargets(infos); len(got) != 1 || got[0] != reboot.Path {
		t.Fatalf("RestartTargets = %v", got)
	}
	if got := StartAllTargets(infos); len(got) != 2 {
		t.Fatalf("StartAllTargets = %v", got)
	}
	if got := StopAllTargets(infos); len(got) != 1 || got[0] != "/p/run" {
		t.Fatalf("StopAllTargets = %v", got)
	}
}

func TestRestartHintAndSummary(t *testing.T) {
	one := stopped("one")
	one.Issues = []string{"ended without stopping (pid 1)"}
	if got := RestartHint(nil); got != "" {
		t.Fatalf("hint for none = %q", got)
	}
	if got := RestartHint([]proj.Info{one}); got != "1 project ended without stopping (a restart?): choose Start all in the tray menu" {
		t.Fatalf("hint for one = %q", got)
	}
	three := []proj.Info{one, one, one}
	if got := RestartHint(three); !strings.HasPrefix(got, "3 projects ended without stopping") {
		t.Fatalf("hint for three = %q", got)
	}

	ok := func(n string) Result { return Result{Name: n, Path: "/" + n, OK: true} }
	bad := func(n, msg string) Result { return Result{Name: n, Path: "/" + n, OK: false, Message: msg} }

	if text, failed := BatchSummary("Start all", []Result{ok("a"), ok("b"), ok("c")}); text != "Start all: 3 started" || failed {
		t.Fatalf("all good = %q %v", text, failed)
	}
	if text, failed := BatchSummary("Restart", []Result{ok("a")}); text != "Restart: 1 watch started again after a restart" || failed {
		t.Fatalf("restart one = %q %v", text, failed)
	}
	if text, failed := BatchSummary("Restart", []Result{ok("a"), ok("b"), ok("c")}); text != "Restart: 3 watches started again after a restart" || failed {
		t.Fatalf("restart three = %q", text)
	}
	text, failed := BatchSummary("Start all", []Result{ok("a"), ok("b"), bad("shop", "cannot connect to srv: timeout")})
	if !failed || text != "Start all: 2 started, 1 failed: shop: cannot connect to srv: timeout" {
		t.Fatalf("one failure = %q %v", text, failed)
	}
	text, _ = BatchSummary("Start all", []Result{bad("a", "x"), bad("b", "y"), bad("c", "z")})
	if text != "Start all: 0 started, 3 failed: a: x (+2 more, see ~/.sftpx/tray.log)" {
		t.Fatalf("three failures = %q", text)
	}
	long := strings.Repeat("long detail ", 40)
	text, _ = BatchSummary("Start all", []Result{bad("a", long)})
	if utf16Len(text) > 250 {
		t.Fatalf("text not cut: %d units", utf16Len(text))
	}
}

func TestRunValue(t *testing.T) {
	cases := []struct{ in, want string }{
		{`C:\Users\alex\bin\sftpx.exe`, `"C:\Users\alex\bin\sftpx.exe" tray`},
		{`C:\Program Files\A&B\sftpx.exe`, `"C:\Program Files\A&B\sftpx.exe" tray`},
		{`C:\Users\Müller\sftpx.exe`, `"C:\Users\Müller\sftpx.exe" tray`},
		{`"C:\quoted\sftpx.exe"`, `"C:\quoted\sftpx.exe" tray`},
	}
	for _, c := range cases {
		if got := RunValue(c.in); got != c.want {
			t.Errorf("RunValue(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestDumpIsJSONAndMatchesMenu(t *testing.T) {
	m := Build(Input{Infos: []proj.Info{running("a&b"), stopped("c")}, Now: time.Now(), HasLog: func(string) bool { return true }})
	var doc map[string]any
	if err := json.Unmarshal(m.Dump(), &doc); err != nil {
		t.Fatalf("dump is not JSON: %v", err)
	}
	if doc["level"] != "warn" || doc["tooltip"] != m.Tooltip {
		t.Fatalf("dump level %v tooltip %v", doc["level"], doc["tooltip"])
	}
	items := doc["items"].([]any)
	row := items[2].(map[string]any)
	if row["text"] != "a&&b\trunning" {
		t.Fatalf("escaped text not in dump: %v", row["text"])
	}
	stop := row["sub"].([]any)[0].(map[string]any)
	if stop["id"] != float64(2000) || stop["action"] != "stop" {
		t.Fatalf("stop item in dump = %v", stop)
	}
}
