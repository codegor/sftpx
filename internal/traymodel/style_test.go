package traymodel

import (
	"encoding/xml"
	"strings"
	"testing"
	"time"

	"sftpx/internal/proj"
)

func macInfos() []proj.Info {
	return []proj.Info{
		{Name: "myproject", Path: "/Users/alex/work/myproject", Remote: "srv:/var/www/myproject", State: "running", LastSync: "2026-12-06T10:00:00Z"},
		{Name: "R&D", Path: "/Users/alex/work/rd", Remote: "srv:/rd", State: "stopped"},
		{Name: "old", Path: "/Users/alex/work/old", State: "missing"},
	}
}

func TestMacRowTextAndNoTab(t *testing.T) {
	now := time.Date(2026, 12, 6, 10, 0, 30, 0, time.UTC)
	m := Build(Input{Infos: macInfos(), Now: now, Style: StyleMac, Ago: func(time.Time, string) string { return "30 s ago" }})
	var texts []string
	var walk func([]Item)
	walk = func(items []Item) {
		for _, it := range items {
			texts = append(texts, it.Text)
			walk(it.Sub)
		}
	}
	walk(m.Items)
	all := strings.Join(texts, "\n")
	if strings.Contains(all, "\t") {
		t.Fatalf("a Mac menu has a tab:\n%s", all)
	}
	for _, want := range []string{"myproject (running)", "R&D (stopped)", "old (missing)", "R&D", "folder not found: /Users/alex/work/old"} {
		if !strings.Contains(all, want) {
			t.Fatalf("missing %q in:\n%s", want, all)
		}
	}
	if strings.Contains(all, "R&&D") {
		t.Fatalf("the Mac menu doubled &:\n%s", all)
	}
}

func TestMacCutsLongLines(t *testing.T) {
	long := strings.Repeat("x", 150)
	infos := []proj.Info{{Name: "p", Path: "/p", State: "problem", Issues: []string{long}}}
	m := Build(Input{Infos: infos, Now: time.Now(), Style: StyleMac})
	sub := m.Items[2].Sub
	last := sub[len(sub)-1].Text
	if n := len([]rune(last)); n != 100 || !strings.HasSuffix(last, "...") {
		t.Fatalf("issue line: %d runes %q", n, last)
	}
}

func TestWinStyleKeepsAmpersandDoubling(t *testing.T) {
	m := Build(Input{Infos: []proj.Info{{Name: "R&D", Path: "/p", State: "running"}}, Now: time.Now()})
	if m.Items[2].Text != "R&&D\trunning" {
		t.Fatalf("win row: %q", m.Items[2].Text)
	}
}

func TestKindOf(t *testing.T) {
	cases := []struct {
		name string
		it   Item
		want ItemKind
	}{
		{"separator", sep(), KindSeparator},
		{"submenu", Item{Text: "x", Sub: []Item{{Text: "y"}}}, KindSubmenu},
		{"action", Item{ID: 7, Text: "Stop", Enabled: true, Action: Action{Kind: ActStop}}, KindAction},
		{"greyed open log", Item{ID: 8, Text: "Open log", Action: Action{Kind: ActOpenLog}}, KindInfo},
		{"header", disabled(StyleMac, "SFTP for Claude Code: ok"), KindInfo},
	}
	for _, c := range cases {
		if got := KindOf(c.it); got != c.want {
			t.Errorf("%s: got %d want %d", c.name, got, c.want)
		}
	}
}

func TestStatusTitle(t *testing.T) {
	want := map[Level]string{LevelNone: "SFTP -", LevelOK: "SFTP", LevelWarn: "SFTP !", LevelBad: "SFTP !!"}
	for l, w := range want {
		if got := StatusTitle(l); got != w {
			t.Errorf("level %v: %q want %q", l, got, w)
		}
	}
}

func TestAgentPathAndPlist(t *testing.T) {
	if got := AgentPath("/Users/alex"); got != "/Users/alex/Library/LaunchAgents/com.sftpx.tray.plist" {
		t.Fatalf("path %q", got)
	}
	want := "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n" +
		"<!DOCTYPE plist PUBLIC \"-//Apple//DTD PLIST 1.0//EN\" \"http://www.apple.com/DTDs/PropertyList-1.0.dtd\">\n" +
		"<plist version=\"1.0\">\n<dict>\n" +
		"\t<key>Label</key>\n\t<string>com.sftpx.tray</string>\n" +
		"\t<key>ProgramArguments</key>\n\t<array>\n\t\t<string>/Users/alex/bin/sftpx</string>\n\t\t<string>tray</string>\n\t</array>\n" +
		"\t<key>EnvironmentVariables</key>\n\t<dict>\n\t\t<key>SFTPX_TRAY_CHILD</key>\n\t\t<string>1</string>\n\t</dict>\n" +
		"\t<key>RunAtLoad</key>\n\t<true/>\n" +
		"\t<key>ProcessType</key>\n\t<string>Interactive</string>\n" +
		"\t<key>LimitLoadToSessionType</key>\n\t<string>Aqua</string>\n" +
		"</dict>\n</plist>\n"
	if got := string(AgentPlist("/Users/alex/bin/sftpx")); got != want {
		t.Fatalf("golden mismatch:\n%s", got)
	}
}

func TestAgentPlistEscapesAndParses(t *testing.T) {
	exe := `/Users/Zoë & "Co" <x>/it's a bin/sftpx`
	var doc struct {
		XMLName xml.Name `xml:"plist"`
		Dict    struct {
			Items []string `xml:"array>string"`
		} `xml:"dict"`
	}
	b := AgentPlist(exe)
	if err := xml.Unmarshal(b, &doc); err != nil {
		t.Fatalf("does not parse: %v\n%s", err, b)
	}
	if !strings.Contains(string(b), "&amp;") || !strings.Contains(string(b), "&lt;x&gt;") {
		t.Fatalf("not escaped:\n%s", b)
	}
}
