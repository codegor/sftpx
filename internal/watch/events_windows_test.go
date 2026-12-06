//go:build windows

package watch

import (
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
	"unicode/utf16"
)

func notifyRecord(action uint32, name string, next uint32) []byte {
	units := utf16.Encode([]rune(name))
	buf := make([]byte, 12+2*len(units))
	binary.LittleEndian.PutUint32(buf[0:], next)
	binary.LittleEndian.PutUint32(buf[4:], action)
	binary.LittleEndian.PutUint32(buf[8:], uint32(2*len(units)))
	for i, u := range units {
		binary.LittleEndian.PutUint16(buf[12+2*i:], u)
	}
	return buf
}

func TestParseNotifyActionsAndOverflow(t *testing.T) {
	x := notifyRecord(actAdded, "x", 14)
	second := notifyRecord(actRemoved, `dir\a.txt`, 0)
	buf := append(x, second...)
	ev := parseNotify(buf, uint32(len(buf)))
	if len(ev) != 2 || ev[0].Path != "x" || ev[0].Kind != Create || ev[1].Path != "dir/a.txt" || ev[1].Kind != Remove {
		t.Fatalf("events = %+v", ev)
	}
	if o := parseNotify(nil, 0); len(o) != 1 || !o[0].Overflow {
		t.Fatalf("zero read = %+v", o)
	}
	if s := parseNotify(notifyRecord(actAdded, "PROGRA~1", 0), 40); len(s) != 1 || !s[0].Overflow {
		t.Fatalf("short name = %+v", s)
	}
}

// nextEvent waits up to 5 s for an event that want accepts; events before it are dropped.
func nextEvent(t *testing.T, src Source, what string, want func(Event) bool) Event {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case ev, ok := <-src.Events():
			if !ok {
				t.Fatalf("%s: the event channel closed", what)
			}
			if want(ev) {
				return ev
			}
		case se := <-src.Errors():
			t.Fatalf("%s: the source failed: %v", what, se.Err)
		case <-deadline:
			t.Fatalf("%s: no matching event within 5 s", what)
		}
	}
}

func isPath(path string, kinds ...Kind) func(Event) bool {
	return func(ev Event) bool {
		if ev.Path != path {
			return false
		}
		for _, k := range kinds {
			if ev.Kind == k {
				return true
			}
		}
		return false
	}
}

// TestWindowsNativeEvents runs the real ReadDirectoryChangesW source: every kind of change, a deep new folder,
// a burst, and a Close that really ends the blocked read (the CancelIoEx path) within 2 s.
func TestWindowsNativeEvents(t *testing.T) {
	root := t.TempDir()
	src := NewNativeSource(root, nil)
	if err := src.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	closed := false
	defer func() {
		if !closed {
			src.Close()
		}
	}()

	a := filepath.Join(root, "a.txt")
	if err := os.WriteFile(a, []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	nextEvent(t, src, "create", isPath("a.txt", Create))
	f, err := os.OpenFile(a, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString("more")
	f.Close()
	nextEvent(t, src, "write", isPath("a.txt", Write))
	if err := os.Rename(a, filepath.Join(root, "b.txt")); err != nil {
		t.Fatal(err)
	}
	nextEvent(t, src, "rename, old name", isPath("a.txt", Remove))
	nextEvent(t, src, "rename, new name", isPath("b.txt", Create))
	if err := os.Remove(filepath.Join(root, "b.txt")); err != nil {
		t.Fatal(err)
	}
	nextEvent(t, src, "delete", isPath("b.txt", Remove))

	if err := os.MkdirAll(filepath.Join(root, "d1", "d2"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "d1", "d2", "deep.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	nextEvent(t, src, "file two levels deep", isPath("d1/d2/deep.txt", Create, Write))

	const burst = 500
	for i := 0; i < burst; i++ {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("burst-%03d.txt", i)), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	seen := map[string]bool{}
	overflow := false
	deadline := time.After(5 * time.Second)
	for len(seen) < burst && !overflow {
		select {
		case ev, ok := <-src.Events():
			if !ok {
				t.Fatal("the event channel closed during the burst")
			}
			if ev.Overflow {
				overflow = true
			} else {
				seen[ev.Path] = true
			}
		case <-deadline:
			t.Fatalf("burst: saw %d of %d paths and no overflow", len(seen), burst)
		}
	}

	began := time.Now()
	src.Close()
	closed = true
	if took := time.Since(began); took >= 1500*time.Millisecond {
		t.Fatalf("Close took %s: the blocked read was not cancelled", took)
	}
	select {
	case <-src.(*winSource).done:
	default:
		t.Fatal("the read loop is still running after Close")
	}
	select {
	case _, ok := <-src.Events():
		for ok {
			_, ok = <-src.Events()
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the event channel was not closed")
	}
}

// TestWindowsShortNameEventIgnored: a file in a folder with a long name may be reported under the 8.3 name of
// the folder; that name must never become a path (the scan finds the real one).
func TestWindowsShortNameEventIgnored(t *testing.T) {
	root := t.TempDir()
	long := filepath.Join(root, "Long Folder Name")
	if err := os.Mkdir(long, 0o755); err != nil {
		t.Fatal(err)
	}
	buf := make([]uint16, 300)
	name, _ := syscall.UTF16PtrFromString(long)
	n, err := syscall.GetShortPathName(name, &buf[0], uint32(len(buf)))
	if err != nil || n == 0 || filepath.Base(syscall.UTF16ToString(buf[:n])) == "Long Folder Name" {
		t.Skip("8.3 short names are off on this volume")
	}
	src := NewNativeSource(root, nil)
	if err := src.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	if err := os.WriteFile(filepath.Join(long, "f.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	nextEvent(t, src, "the file in the long folder", func(ev Event) bool {
		if hasShortName(ev.Path) {
			t.Fatalf("an 8.3 name became a path: %q", ev.Path)
		}
		return ev.Path == "Long Folder Name/f.txt" || ev.Overflow
	})
	deadline := time.After(300 * time.Millisecond)
	for {
		select {
		case ev := <-src.Events():
			if hasShortName(ev.Path) {
				t.Fatalf("an 8.3 name became a path: %q", ev.Path)
			}
		case <-deadline:
			return
		}
	}
}
