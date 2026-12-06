package cli

import (
	"strings"
	"testing"
	"time"
)

func TestDeletePromptText(t *testing.T) {
	paths := make([]string, 340)
	for i := range paths {
		paths[i] = "storage/cache/a.php"
	}
	text := deletePromptText("myproject", "srv:/var/www/myproject", paths)
	lines := strings.Split(text, "\n")
	if lines[0] != "sftpx: myproject" || lines[1] != "Delete 340 files on srv:/var/www/myproject ?" {
		t.Fatalf("head = %q", lines[:2])
	}
	if len(lines) != 13 || lines[12] != "  ... and 330 more" {
		t.Fatalf("lines = %d, last %q", len(lines), lines[len(lines)-1])
	}
	one := deletePromptText("p", "h:/r", []string{"a\tb\nc"})
	if !strings.Contains(one, "Delete 1 file on h:/r ?") || !strings.Contains(one, "  a?b?c") {
		t.Fatalf("one = %q", one)
	}
}

func TestShortenPathKeepsEnds(t *testing.T) {
	long := strings.Repeat("x", 100) + "END"
	got := shortenPath(long, 20)
	if len([]rune(got)) != 19 || !strings.HasSuffix(got, "END") || !strings.Contains(got, "…") {
		t.Fatalf("shortened = %q", got)
	}
}

func TestAgoText(t *testing.T) {
	now := time.Date(2026, 12, 2, 14, 0, 0, 0, time.Local)
	cases := map[time.Duration]string{
		2 * time.Second:  "just now",
		12 * time.Second: "12 s ago",
		3 * time.Minute:  "3 min ago",
		2 * time.Hour:    "2 h ago",
	}
	for d, want := range cases {
		if got := agoText(now, now.Add(-d)); got != want {
			t.Errorf("ago %v = %q, want %q", d, got, want)
		}
	}
	if got := agoText(now, now.Add(-30*time.Hour)); got != "yesterday" && got != "2026-12-01" {
		t.Errorf("30 h ago = %q", got)
	}
}
