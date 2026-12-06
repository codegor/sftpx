//go:build windows

package cli

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The balloon is a notification-area balloon (Shell_NotifyIconW, NIF_INFO): no PowerShell, no COM, no app id.
// One goroutine, locked to its OS thread, owns the hidden window and the icon, because a window belongs to its
// thread, and it pumps that thread's messages: the balloon events arrive only through them.
const (
	nimAdd         = 0
	nimModify      = 1
	nimDelete      = 2
	nimSetVersion  = 4
	nifMessage     = 0x1
	nifIcon        = 0x2
	nifTip         = 0x4
	nifInfo        = 0x10
	niifInfo       = 0x1
	niifWarning    = 0x2
	iconVersion4   = 4
	wmUser         = 0x0400
	trayCallback   = wmUser + 1
	trayIconID     = 1
	idiInformation = 32516
	errClassExists = 1410
	pmRemove       = 0x1
	balloonTick    = 100 * time.Millisecond
)

var (
	winUser32            = windows.NewLazySystemDLL("user32.dll")
	shell32              = windows.NewLazySystemDLL("shell32.dll")
	kernel32             = windows.NewLazySystemDLL("kernel32.dll")
	procRegisterClassExW = winUser32.NewProc("RegisterClassExW")
	procCreateWindowExW  = winUser32.NewProc("CreateWindowExW")
	procDefWindowProcW   = winUser32.NewProc("DefWindowProcW")
	procDestroyWindow    = winUser32.NewProc("DestroyWindow")
	procLoadIconW        = winUser32.NewProc("LoadIconW")
	procPeekMessageW     = winUser32.NewProc("PeekMessageW")
	procTranslateMessage = winUser32.NewProc("TranslateMessage")
	procDispatchMessageW = winUser32.NewProc("DispatchMessageW")
	procShellNotifyIconW = shell32.NewProc("Shell_NotifyIconW")
	procGetModuleHandleW = kernel32.NewProc("GetModuleHandleW")
	wndProcAddr          = syscall.NewCallback(toastWndProc)
)

// notifyIconData is NOTIFYICONDATAW for Windows Vista and later (cbSize 976 on 64-bit Windows). UTimeout is the
// union with uVersion.
type notifyIconData struct {
	CbSize          uint32
	HWnd            uintptr
	UID             uint32
	UFlags          uint32
	CallbackMessage uint32
	HIcon           uintptr
	SzTip           [128]uint16
	DwState         uint32
	DwStateMask     uint32
	SzInfo          [256]uint16
	UTimeout        uint32
	SzInfoTitle     [64]uint16
	DwInfoFlags     uint32
	GuidItem        [16]byte
	HBalloonIcon    uintptr
}

type wndClassEx struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     uintptr
	HIcon         uintptr
	HCursor       uintptr
	HbrBackground uintptr
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       uintptr
}

type winMsg struct {
	HWnd     uintptr
	Message  uint32
	WParam   uintptr
	LParam   uintptr
	Time     uint32
	Pt       struct{ X, Y int32 }
	LPrivate uint32
}

type balloonRequest struct {
	title, body string
	warn        bool
	reply       chan error
}

var (
	balloonOnce     sync.Once
	balloonRequests = make(chan balloonRequest)
	balloonWaits    = make(chan chan struct{})
	balloonNote     func(string)
	// desktopCheck is HasDesktop; a test replaces it to see the "no desktop" path.
	desktopCheck = HasDesktop
	// activeIcon is used only on the balloon thread (the window procedure runs there, inside DispatchMessageW).
	activeIcon *trayIcon
)

// platformToaster is the balloon on Windows. note gets the "toast not shown" lines.
func platformToaster(note func(string)) toaster {
	balloonNote = note
	return toaster{show: winBalloon, settle: settleBalloons}
}

func winBalloon(title, body string, warn bool) error {
	if !desktopCheck() {
		return errors.New("no desktop in this session (a service or an ssh logon)")
	}
	balloonOnce.Do(func() { go balloonLoop() })
	reply := make(chan error, 1)
	balloonRequests <- balloonRequest{title: title, body: body, warn: warn, reply: reply}
	return <-reply
}

// settleBalloons waits until every balloon sent so far was closed (or given up on), at most limit.
func settleBalloons(limit time.Duration) {
	done := make(chan struct{})
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case balloonWaits <- done:
	case <-timer.C:
		return
	}
	select {
	case <-done:
	case <-timer.C:
	}
}

func balloonLoop() {
	runtime.LockOSThread()
	icon := &trayIcon{}
	activeIcon = icon
	var waits []chan struct{}
	var tick *time.Ticker
	for {
		var tickC <-chan time.Time
		if tick != nil {
			tickC = tick.C
		}
		select {
		case req := <-balloonRequests:
			req.reply <- icon.show(req.title, req.body, req.warn)
			if tick == nil && icon.added {
				tick = time.NewTicker(balloonTick)
			}
		case w := <-balloonWaits:
			waits = append(waits, w)
		case <-tickC:
		}
		pumpMessages()
		now := time.Now()
		for _, body := range icon.book.expire(now) {
			if balloonNote != nil {
				balloonNote("note: toast not shown by Windows (Focus Assist?): " + body)
			}
		}
		if icon.book.allClosed() {
			for _, w := range waits {
				close(w)
			}
			waits = nil
		}
		if icon.added && icon.book.canRemoveIcon(now) {
			icon.remove()
		}
		if !icon.added && tick != nil {
			tick.Stop()
			tick = nil
		}
	}
}

// pumpMessages hands the waiting messages of this thread to the window procedure.
func pumpMessages() {
	var m winMsg
	for {
		r, _, _ := procPeekMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0, pmRemove)
		if r == 0 {
			return
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
}

type trayIcon struct {
	hwnd  uintptr
	added bool
	book  balloonBook
}

func (t *trayIcon) show(title, body string, warn bool) error {
	if t.hwnd == 0 {
		hwnd, err := messageWindow()
		if err != nil {
			return err
		}
		t.hwnd = hwnd
	}
	var nid notifyIconData
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.HWnd = t.hwnd
	nid.UID = trayIconID
	if !t.added {
		icon, _, _ := procLoadIconW.Call(0, idiInformation)
		nid.UFlags = nifIcon | nifTip | nifMessage
		nid.HIcon = icon
		nid.CallbackMessage = trayCallback
		fillUTF16(nid.SzTip[:], toastTitle)
		if err := shellCall(nimAdd, &nid); err != nil {
			return err
		}
		t.added = true
		ver := notifyIconData{CbSize: nid.CbSize, HWnd: t.hwnd, UID: trayIconID, UTimeout: iconVersion4}
		shellCall(nimSetVersion, &ver)
	}
	nid.UFlags = nifInfo
	nid.DwInfoFlags = niifInfo
	if warn {
		nid.DwInfoFlags = niifWarning
	}
	fillUTF16(nid.SzInfoTitle[:], title)
	fillUTF16(nid.SzInfo[:], body)
	if err := shellCall(nimModify, &nid); err != nil {
		return err
	}
	t.book.sent(body, time.Now())
	return nil
}

func (t *trayIcon) remove() {
	if t.added {
		nid := notifyIconData{CbSize: uint32(unsafe.Sizeof(notifyIconData{})), HWnd: t.hwnd, UID: trayIconID}
		shellCall(nimDelete, &nid)
		t.added = false
	}
	if t.hwnd != 0 {
		procDestroyWindow.Call(t.hwnd)
		t.hwnd = 0
	}
	t.book.reset()
}

func shellCall(msg uintptr, nid *notifyIconData) error {
	r, _, err := procShellNotifyIconW.Call(msg, uintptr(unsafe.Pointer(nid)))
	if r == 0 {
		return fmt.Errorf("Shell_NotifyIconW: %v", err)
	}
	return nil
}

// messageWindow makes the hidden window the icon reports to. Its class is registered once.
func messageWindow() (uintptr, error) {
	inst, _, _ := procGetModuleHandleW.Call(0)
	className, err := windows.UTF16PtrFromString("sftpx-toast")
	if err != nil {
		return 0, err
	}
	wc := wndClassEx{
		CbSize:        uint32(unsafe.Sizeof(wndClassEx{})),
		LpfnWndProc:   wndProcAddr,
		HInstance:     inst,
		LpszClassName: className,
	}
	if r, _, err := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
		if errno, ok := err.(syscall.Errno); !ok || errno != errClassExists {
			return 0, fmt.Errorf("RegisterClassExW: %v", err)
		}
	}
	const hwndMessage = ^uintptr(2)
	hwnd, _, err := procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(className)), uintptr(unsafe.Pointer(className)),
		0, 0, 0, 0, 0, hwndMessage, 0, inst, 0)
	if hwnd == 0 {
		return 0, fmt.Errorf("CreateWindowExW: %v", err)
	}
	return hwnd, nil
}

func toastWndProc(hwnd, msg, wparam, lparam uintptr) uintptr {
	if msg == trayCallback && activeIcon != nil {
		activeIcon.book.event(uint32(lparam & 0xffff))
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, msg, wparam, lparam)
	return r
}

// fillUTF16 copies s into a fixed buffer and keeps the terminating zero.
func fillUTF16(dst []uint16, s string) {
	src := utf16.Encode([]rune(s))
	n := min(len(src), len(dst)-1)
	copy(dst, src[:n])
	dst[n] = 0
}
