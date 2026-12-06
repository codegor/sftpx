//go:build windows

package tray

import (
	"errors"
	"fmt"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows/registry"

	"sftpx/internal/traymodel"
)

func uniqueSuffix(t *testing.T) string {
	return fmt.Sprintf("%s-%d", t.Name(), time.Now().UnixNano())
}

func TestNotifyIconDataSize(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) == 8 && unsafe.Sizeof(notifyIconData{}) != 976 {
		t.Fatalf("notifyIconData is %d bytes, want 976", unsafe.Sizeof(notifyIconData{}))
	}
}

func TestIconsCreate(t *testing.T) {
	a := &winHost{}
	if err := a.makeIcons(); err != nil {
		t.Fatal(err)
	}
	for l := range a.icons {
		for s := range a.icons[l] {
			if a.icons[l][s] == 0 {
				t.Fatalf("icon %d/%d is zero", l, s)
			}
			if r, _, _ := procDestroyIcon.Call(a.icons[l][s]); r == 0 {
				t.Fatalf("DestroyIcon %d/%d failed", l, s)
			}
		}
	}
}

func TestSingleInstance(t *testing.T) {
	id := "-" + uniqueSuffix(t)
	release, err := Acquire(id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Acquire(id); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("second Acquire = %v", err)
	}
	if !Exists(id) {
		t.Fatal("Exists is false while held")
	}
	release()
	if Exists(id) {
		t.Fatal("Exists is true after release")
	}
}

func TestAutostartRoundTrip(t *testing.T) {
	key := `Software\sftpx-test\` + uniqueSuffix(t)
	defer registry.DeleteKey(registry.CURRENT_USER, key)
	const name = "SFTP for Claude Code"
	first := traymodel.RunValue(`C:\sftpx-test\sftpx.exe`)
	other := traymodel.RunValue(`C:\sftpx-test\other\sftpx.exe`)

	if _, present, err := Current(key, name); err != nil || present {
		t.Fatalf("absent value: present %v err %v", present, err)
	}
	if state, _, err := Install(key, name, first); err != nil || state != "installed" {
		t.Fatalf("install = %q %v", state, err)
	}
	if data, present, _ := Current(key, name); !present || data != first {
		t.Fatalf("data = %q", data)
	}
	if state, _, _ := Install(key, name, first); state != "unchanged" {
		t.Fatalf("second install = %q", state)
	}
	if state, old, _ := Install(key, name, other); state != "changed" || old != first {
		t.Fatalf("changed = %q old %q", state, old)
	}
	if removed, err := Uninstall(key, name); err != nil || !removed {
		t.Fatalf("uninstall = %v %v", removed, err)
	}
	if removed, err := Uninstall(key, name); err != nil || removed {
		t.Fatalf("second uninstall = %v %v", removed, err)
	}
}

func TestMenuBuildsHMENU(t *testing.T) {
	items := []traymodel.Item{
		{Text: "SFTP for Claude Code: problem"},
		{Sep: true},
		{Text: "alpha\trunning", Enabled: true, Sub: []traymodel.Item{{ID: 2000, Text: "Stop", Enabled: true}, {Text: "last sync -"}}},
		{ID: 1004, Text: "Exit tray (watches keep running)", Enabled: true},
	}
	h := buildMenu(items)
	if h == 0 {
		t.Fatal("buildMenu returned 0")
	}
	count, _, _ := procGetMenuItemCount.Call(h)
	if count != uintptr(len(items)) {
		t.Fatalf("top level has %d items, want %d", count, len(items))
	}
	if r, _, _ := procDestroyMenu.Call(h); r == 0 {
		t.Fatal("DestroyMenu failed")
	}
}
