//go:build windows

package cli

import (
	"context"
	"syscall"
	"unsafe"

	"sftpx/internal/watch"
)

var (
	user32                        = syscall.NewLazyDLL("user32.dll")
	procMessageBoxW               = user32.NewProc("MessageBoxW")
	procGetProcessWindowStation   = user32.NewProc("GetProcessWindowStation")
	procGetUserObjectInformationW = user32.NewProc("GetUserObjectInformationW")
)

const (
	uoiFlags         = 1
	wsfVisible       = 1
	mbYesNoWarnTop   = 0x4 | 0x30 | 0x100 | 0x10000 | 0x40000
	idYes            = 6
	windowsPromptCap = "SFTP for Claude Code"
)

// HasDesktop: an interactive window station is visible; a service or an ssh logon session is not.
func HasDesktop() bool {
	h, _, _ := procGetProcessWindowStation.Call()
	if h == 0 {
		return false
	}
	var info [3]uint32
	var need uint32
	r, _, _ := procGetUserObjectInformationW.Call(h, uoiFlags, uintptr(unsafe.Pointer(&info[0])),
		uintptr(len(info)*4), uintptr(unsafe.Pointer(&need)))
	return r != 0 && info[2]&wsfVisible != 0
}

type windowsAsker struct{}

// ConfirmDeletes blocks in its own goroutine until the user answers. No is the default button.
func (windowsAsker) ConfirmDeletes(_ context.Context, project, remote string, paths []string) (watch.Answer, error) {
	text, _ := syscall.UTF16PtrFromString(deletePromptText(project, remote, paths))
	title, _ := syscall.UTF16PtrFromString(windowsPromptCap)
	ret, _, _ := procMessageBoxW.Call(0, uintptr(unsafe.Pointer(text)), uintptr(unsafe.Pointer(title)), mbYesNoWarnTop)
	if ret == idYes {
		return watch.Yes, nil
	}
	return watch.No, nil
}

func platformAsker() watch.Asker {
	if !HasDesktop() {
		return noDesktopAsker{}
	}
	return windowsAsker{}
}
