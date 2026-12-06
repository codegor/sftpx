package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"sftpx/internal/config"
	"sftpx/internal/transport"
)

var toastNow = time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)

func TestBrowserCommandPerOS(t *testing.T) {
	none := func(string) string { return "" }
	display := func(k string) string {
		if k == "DISPLAY" {
			return ":0"
		}
		return ""
	}
	const url = "http://127.0.0.1:1/x/"
	name, args, ok := browserCommand("windows", url, none)
	if !ok || name != "rundll32.exe" || len(args) != 2 || args[0] != "url.dll,FileProtocolHandler" || args[1] != url {
		t.Errorf("windows: %q %v %v", name, args, ok)
	}
	if name, args, ok := browserCommand("darwin", url, none); !ok || name != "open" || len(args) != 1 || args[0] != url {
		t.Errorf("darwin: %q %v %v", name, args, ok)
	}
	if _, _, ok := browserCommand("linux", url, none); ok {
		t.Error("linux without DISPLAY or WAYLAND_DISPLAY must not try a browser")
	}
	if _, _, ok := browserCommand("plan9", url, display); ok {
		t.Error("an unknown system opens nothing")
	}
}

func TestToastTextFitsABalloon(t *testing.T) {
	got := toastText(strings.Repeat("a", 400) + "\x01")
	if units := len(utf16.Encode([]rune(got))); units > toastMaxUnits || !strings.HasSuffix(got, "…") {
		t.Fatalf("%d units, ends %q", units, got[len(got)-3:])
	}
	if got := toastText("a\x01b"); got != "a?b" {
		t.Fatalf("control character: %q", got)
	}
}

func TestToastCoalescesAfterThree(t *testing.T) {
	var shown []string
	n := &toastNotifier{project: "myproject", show: func(_, body string, _ bool) error {
		shown = append(shown, body)
		return nil
	}, buckets: map[string]*toastBucket{}, seen: map[string]time.Time{}}
	for i := 1; i <= 8; i++ {
		n.handle(toastNow, toastItem{kind: "conflict", body: fmt.Sprintf("myproject: conflict in f%d.txt", i)})
	}
	if len(shown) != 3 {
		t.Fatalf("shown %d toasts in the window, want 3: %v", len(shown), shown)
	}
	n.flush(toastNow.Add(toastWindow))
	if len(shown) != 4 || shown[3] != "myproject: 5 more conflicts. Run: sftpx status" {
		t.Fatalf("window end: %v", shown)
	}
	n.handle(toastNow.Add(20*time.Second), toastItem{kind: "mode", body: "myproject: file events failed"})
	n.handle(toastNow.Add(30*time.Second), toastItem{kind: "mode", body: "myproject: file events failed"})
	if len(shown) != 5 {
		t.Fatalf("the same body twice within 60 s is shown once: %v", shown)
	}
}

func TestToastProblemOnlyForPermission(t *testing.T) {
	n := &toastNotifier{project: "myproject", show: func(string, string, bool) error { return nil }, queue: make(chan toastItem, 16)}
	n.Problem("a.txt", "server", "refused")
	if len(n.queue) != 0 {
		t.Fatal("a server problem must not toast")
	}
	n.Problem("config/app.php", "permission", "owner root")
	if len(n.queue) != 1 {
		t.Fatal("a permission problem toasts")
	}
}

func TestChooseToasterWritesTheTestFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "toasts.txt")
	t.Setenv("SFTPX_TEST_TOAST_FILE", path)
	if err := chooseToaster(nil).show("SFTP for Claude Code", "shop: hi", true); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "SFTP for Claude Code\tshop: hi\n" {
		t.Fatalf("file %q: %v", data, err)
	}
}

func TestStartStallFromEnvironment(t *testing.T) {
	t.Setenv("SFTPX_TEST_START_STALL_MS", "1500")
	if got := startStall(); got != 1500*time.Millisecond {
		t.Fatalf("startStall = %v", got)
	}
	t.Setenv("SFTPX_TEST_START_STALL_MS", "")
	if got := startStall(); got != startStallNormal {
		t.Fatalf("startStall without the hook = %v", got)
	}
}

func TestCountingWriterCountsListRecords(t *testing.T) {
	pw := &phaseWriter{root: t.TempDir(), phase: "list"}
	pw.count(40)
	var out strings.Builder
	c := &countingWriter{w: &out, pw: pw}
	c.Write([]byte("USER\talex\x00ROOT\tw\talex\x00w\tf\t3\t1.0\talex\ta"))
	c.Write([]byte(".txt\x00"))
	if pw.phase != "fetch" || pw.n != 3 || out.Len() == 0 {
		t.Fatalf("phase %q progress %d after 3 NUL-ended records received, want fetch 3", pw.phase, pw.n)
	}
}

// TestListPhaseProgressesWhileTheServerLists runs the real list request over the long-lived connection with a
// listing that takes longer than the stall limit: the phase must move all the time (7.1.2).
func TestListPhaseProgressesWhileTheServerLists(t *testing.T) {
	t.Setenv(transport.FakeEnv, "1")
	rem, err := transport.New(&config.Config{Host: "h", RemotePath: t.TempDir()})
	if err != nil {
		t.Skip("no bash for the fake remote: ", err)
	}
	conn := transport.NewConn(rem, transport.ConnEvents{})
	defer conn.Close()
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, ".sftpx", "lock"), 0o755)
	stalled := make(chan struct{})
	pw := startPhases(root, 1, "poll", time.Now(), 2*time.Second, func() { close(stalled) })
	defer pw.end()
	pw.set("list", 0)
	var seen []int
	slowList := `for i in 1 2 3 4 5; do printf 'w\tf\t1\t1.0\talex\tf%d\0' $i; sleep 0.8; done`
	counter := &countingWriter{w: io.Discard, pw: pw}
	err = conn.RunProgress(context.Background(), slowList, nil, counter, nil, func(n int) {
		seen = append(seen, n)
		pw.count(n)
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-stalled:
		t.Fatalf("the watchdog fired during a listing that made progress: %s", pw.stallText())
	default:
	}
	pw.mu.Lock()
	phase, n := pw.phase, pw.n
	pw.mu.Unlock()
	if len(seen) < 3 || phase != "fetch" || n != 5 {
		t.Fatalf("list progress %v, end %s/%d; want counts while the server lists, then fetch/5", seen, phase, n)
	}
}

func TestHangPhaseHook(t *testing.T) {
	pw := &phaseWriter{root: t.TempDir(), stall: time.Hour}
	t.Setenv("SFTPX_TEST_HANG_PHASE", "list")
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if err := pw.enter(ctx, "scan"); err != nil {
		t.Fatalf("another phase is not held: %v", err)
	}
	if err := pw.enter(ctx, "list"); err == nil || pw.n != 0 {
		t.Fatalf("a held phase ends only with the watchdog: %v, n %d", err, pw.n)
	}
	t.Setenv("SFTPX_TEST_HANG_PHASE", "slow:list")
	if err := pw.enter(context.Background(), "list"); err != nil || pw.n != 50 {
		t.Fatalf("slow phase: %v, n %d (want 50 steps)", err, pw.n)
	}
}

func TestLogRejectsANegativeCount(t *testing.T) {
	var out, errb strings.Builder
	code := Run([]string{"log", "-n", "-1", "--no-follow"}, strings.NewReader(""), &out, &errb)
	if code != 2 || !strings.Contains(errb.String(), "-n") {
		t.Fatalf("exit %d, stderr %q", code, errb.String())
	}
}
