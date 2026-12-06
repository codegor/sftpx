//go:build windows

package cli

import (
	"os"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"sftpx/internal/watch"
)

var (
	procFindWindowW     = user32.NewProc("FindWindowW")
	procPostMessageW    = user32.NewProc("PostMessageW")
	procGetDlgItemTextW = user32.NewProc("GetDlgItemTextW")
)

const (
	wmCommand  = 0x0111
	idNo       = 7
	staticText = 0xFFFF
)

func findPromptWindow(t *testing.T) uintptr {
	t.Helper()
	title, _ := syscall.UTF16PtrFromString(windowsPromptCap)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if h, _, _ := procFindWindowW.Call(0, uintptr(unsafe.Pointer(title))); h != 0 {
			return h
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("the delete window never appeared")
	return 0
}

func windowText(h uintptr) string {
	buf := make([]uint16, 2048)
	n, _, _ := procGetDlgItemTextW.Call(h, staticText, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return syscall.UTF16ToString(buf[:n])
}

// TestWindowsMessageBoxYesNo shows the real window twice and answers it by posting the button command.
func TestWindowsMessageBoxYesNo(t *testing.T) {
	if !HasDesktop() {
		t.Skip("no visible desktop in this session")
	}
	paths := []string{"storage/cache/a.php", "storage/cache/b.php", "c.txt"}
	for _, c := range []struct {
		name string
		id   uintptr
		want watch.Answer
	}{{"no", idNo, watch.No}, {"yes", idYes, watch.Yes}} {
		type reply struct {
			ans watch.Answer
			err error
		}
		got := make(chan reply, 1)
		go func() {
			ans, err := windowsAsker{}.ConfirmDeletes(t.Context(), "myproject", "srv:/var/www/myproject", paths)
			got <- reply{ans, err}
		}()
		h := findPromptWindow(t)
		text := windowText(h)
		if !strings.HasPrefix(text, "sftpx: myproject\r\nDelete 3 files on srv:/var/www/myproject ?") && !strings.HasPrefix(text, "sftpx: myproject\nDelete 3 files on srv:/var/www/myproject ?") {
			t.Errorf("%s: window text = %q", c.name, text)
		}
		if !strings.Contains(text, "storage/cache/a.php") {
			t.Errorf("%s: window text lacks the first path: %q", c.name, text)
		}
		if r, _, _ := procPostMessageW.Call(h, wmCommand, c.id, 0); r == 0 {
			t.Fatalf("%s: cannot post the button command", c.name)
		}
		select {
		case r := <-got:
			if r.err != nil || r.ans != c.want {
				t.Errorf("%s: answer %v, error %v, want %v", c.name, r.ans, r.err, c.want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: the window did not close", c.name)
		}
	}
}

// TestWindowsHasDesktopOnConsole: an interactive logon (console or remote desktop) has a visible window station.
func TestWindowsHasDesktopOnConsole(t *testing.T) {
	if os.Getenv("SESSIONNAME") == "" {
		t.Skip("not an interactive session (no SESSIONNAME)")
	}
	if !HasDesktop() {
		t.Fatal("HasDesktop() is false in an interactive session")
	}
}
