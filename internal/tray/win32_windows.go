//go:build windows

package tray

import (
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	wmApp            = 0x8000
	msgIcon          = wmApp + 1 // the notification-area callback
	msgRefresh       = wmApp + 2 // a new snapshot is waiting in app.pending
	msgJob           = wmApp + 3 // an action finished: flush balloons, wake the worker
	msgBalloon       = wmApp + 5 // a balloon was queued
	wmNull           = 0x0000
	wmClose          = 0x0010
	wmDestroy        = 0x0002
	wmQueryEnd       = 0x0011
	wmEndSession     = 0x0016
	wmCommand        = 0x0111
	wmContextMenu    = 0x007B
	ninSelect        = 0x0400
	ninKeySelect     = 0x0401
	nimAdd           = 0
	nimModify        = 1
	nimDelete        = 2
	nimSetVersion    = 4
	nifMessage       = 0x1
	nifIcon          = 0x2
	nifTip           = 0x4
	nifInfo          = 0x10
	nifShowTip       = 0x80
	niifInfo         = 0x1
	niifWarning      = 0x2
	niifNoSound      = 0x10
	trayIconUID      = 1
	trayVersion      = 4
	mfString         = 0x0000
	mfGrayed         = 0x0001
	mfSeparator      = 0x0800
	mfPopup          = 0x0010
	tpmReturnCmd     = 0x0100
	tpmRightButton   = 0x0002
	tpmNoNotify      = 0x0080
	mbYesNo          = 0x00000004
	mbIconQuestion   = 0x00000020
	mbTopmost        = 0x00040000
	mbSetForeground  = 0x00010000
	idYes            = 6
	smCxSmIcon       = 49
	lrDefaultColor   = 0x00000000
	iconVersion      = 0x00030000
	errAlreadyExists = 183
	synchronize      = 0x00100000
	wsOverlapped     = 0x00000000
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	shell32  = windows.NewLazySystemDLL("shell32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procRegisterClassExW         = user32.NewProc("RegisterClassExW")
	procCreateWindowExW          = user32.NewProc("CreateWindowExW")
	procDefWindowProcW           = user32.NewProc("DefWindowProcW")
	procDestroyWindow            = user32.NewProc("DestroyWindow")
	procPostMessageW             = user32.NewProc("PostMessageW")
	procPostQuitMessage          = user32.NewProc("PostQuitMessage")
	procGetMessageW              = user32.NewProc("GetMessageW")
	procTranslateMessage         = user32.NewProc("TranslateMessage")
	procDispatchMessageW         = user32.NewProc("DispatchMessageW")
	procRegisterWindowMessageW   = user32.NewProc("RegisterWindowMessageW")
	procCreatePopupMenu          = user32.NewProc("CreatePopupMenu")
	procAppendMenuW              = user32.NewProc("AppendMenuW")
	procTrackPopupMenu           = user32.NewProc("TrackPopupMenu")
	procDestroyMenu              = user32.NewProc("DestroyMenu")
	procSetForegroundWindow      = user32.NewProc("SetForegroundWindow")
	procMessageBoxW              = user32.NewProc("MessageBoxW")
	procGetSystemMetrics         = user32.NewProc("GetSystemMetrics")
	procCreateIconFromResourceEx = user32.NewProc("CreateIconFromResourceEx")
	procDestroyIcon              = user32.NewProc("DestroyIcon")
	procShellNotifyIconW         = shell32.NewProc("Shell_NotifyIconW")
	procGetModuleHandleW         = kernel32.NewProc("GetModuleHandleW")
	procCreateMutexW             = kernel32.NewProc("CreateMutexW")
	procOpenMutexW               = kernel32.NewProc("OpenMutexW")
	procCloseHandle              = kernel32.NewProc("CloseHandle")

	wndProcCallback = syscall.NewCallback(wndProc)
)

// notifyIconData is NOTIFYICONDATAW of Windows Vista and later: 976 bytes on 64-bit Windows.
type notifyIconData struct {
	CbSize           uint32
	HWnd             uintptr
	UID              uint32
	UFlags           uint32
	UCallbackMessage uint32
	HIcon            uintptr
	SzTip            [128]uint16
	DwState          uint32
	DwStateMask      uint32
	SzInfo           [256]uint16
	UVersion         uint32
	SzInfoTitle      [64]uint16
	DwInfoFlags      uint32
	GuidItem         [16]byte
	HBalloonIcon     uintptr
}

type wndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

type winMsg struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      struct{ X, Y int32 }
}

func utf16Buf(dst []uint16, s string) {
	u := windows.StringToUTF16(s)
	if len(u) > len(dst) {
		u = append(u[:len(dst)-1], 0)
	}
	copy(dst, u)
}

func getModuleHandle() uintptr {
	h, _, _ := procGetModuleHandleW.Call(0)
	return h
}

func postMessage(hwnd uintptr, msg uint32, wParam, lParam uintptr) {
	procPostMessageW.Call(hwnd, uintptr(msg), wParam, lParam)
}

func systemMetric(index int) int {
	v, _, _ := procGetSystemMetrics.Call(uintptr(index))
	return int(v)
}

func shellNotify(cmd uintptr, nid *notifyIconData) bool {
	r, _, _ := procShellNotifyIconW.Call(cmd, uintptr(unsafe.Pointer(nid)))
	return r != 0
}

var procGetMenuItemCount = user32.NewProc("GetMenuItemCount")
