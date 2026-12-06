//go:build windows

package tray

import (
	"fmt"
	"os"
	"runtime"
	"runtime/debug"
	"unsafe"

	"golang.org/x/sys/windows"

	"sftpx/internal/trayicon"
	"sftpx/internal/traymodel"
)

// app is the one tray of this process; the window procedure is a plain function, so it reaches the host here.
var app *winHost

// winHost is the Win32 half of the tray: the hidden window, the notification-area icon and the popup menu.
// Every decision is in the controller (core.go).
type winHost struct {
	ctl       *controller
	hwnd      uintptr
	tbCreated uint32
	sizeIdx   int
	icons     [4][2]uintptr
	menuOpen  bool
	modalOpen bool
}

// Run is the tray: one icon, one menu, refreshed from the project states until Exit. It returns ErrAlreadyRunning
// when another tray of this session holds the mutex.
func Run(c Config) (err error) {
	runtime.LockOSThread()
	if c.Logf == nil {
		c.Logf = Logf
	}
	release, err := Acquire(c.ID)
	if err != nil {
		return err
	}
	defer release()
	if err := RotateLog(); err != nil {
		c.Logf("log rotation: %v", err)
	}
	if err := WritePid(c.ID, os.Getpid()); err != nil {
		c.Logf("pid file: %v", err)
	}
	RemoveErr()

	h := &winHost{}
	ctl := newController(c, h)
	h.ctl = ctl
	app = h
	defer func() {
		if r := recover(); r != nil {
			c.Logf("the tray stopped by a panic: %v\n%s", r, debug.Stack())
			h.RemoveIcon()
			err = fmt.Errorf("tray panic: %v", r)
		}
		RemovePid(c.ID)
	}()

	if err := h.createWindow(c.ID); err != nil {
		return err
	}
	h.tbCreated = registerMessage("TaskbarCreated")
	if err := h.makeIcons(); err != nil {
		return err
	}
	ctl.Start()
	h.loop()
	h.RemoveIcon()
	ctl.Close()
	return nil
}

func (h *winHost) MenuStyle() traymodel.Style {
	return traymodel.StyleWin
}

func (h *winHost) PostRefresh() {
	postMessage(h.hwnd, msgRefresh, 0, 0)
}

func (h *winHost) PostJob() {
	postMessage(h.hwnd, msgJob, 0, 0)
}

func (h *winHost) PostQuit() {
	postMessage(h.hwnd, wmClose, 0, 0)
}

func (h *winHost) iconData(level traymodel.Level, tip string) notifyIconData {
	nid := notifyIconData{CbSize: uint32(unsafe.Sizeof(notifyIconData{})), HWnd: h.hwnd, UID: trayIconUID,
		UCallbackMessage: msgIcon, HIcon: h.icons[level][h.sizeIdx]}
	utf16Buf(nid.SzTip[:], tip)
	return nid
}

func (h *winHost) AddIcon(level traymodel.Level, tip string) bool {
	nid := h.iconData(level, tip)
	nid.UFlags = nifMessage | nifIcon | nifTip | nifShowTip
	if !shellNotify(nimAdd, &nid) {
		return false
	}
	ver := h.iconData(level, tip)
	ver.UVersion = trayVersion
	shellNotify(nimSetVersion, &ver)
	return true
}

func (h *winHost) ModifyIcon(level traymodel.Level, tip string, levelChanged, tipChanged bool) bool {
	var flags uint32
	if levelChanged {
		flags |= nifIcon
	}
	if tipChanged {
		flags |= nifTip
	}
	nid := h.iconData(level, tip)
	nid.UFlags = flags
	return shellNotify(nimModify, &nid)
}

func (h *winHost) RemoveIcon() {
	nid := notifyIconData{CbSize: uint32(unsafe.Sizeof(notifyIconData{})), HWnd: h.hwnd, UID: trayIconUID}
	shellNotify(nimDelete, &nid)
}

// MenuChanged does nothing: the popup is built when it opens.
func (h *winHost) MenuChanged(*traymodel.Menu, bool) {}

func (h *winHost) ShowBalloon(text string, warn bool) bool {
	nid := notifyIconData{CbSize: uint32(unsafe.Sizeof(notifyIconData{})), HWnd: h.hwnd, UID: trayIconUID, UFlags: nifInfo}
	utf16Buf(nid.SzInfo[:], text)
	utf16Buf(nid.SzInfoTitle[:], balloonTitle)
	nid.DwInfoFlags = niifInfo | niifNoSound
	if warn {
		nid.DwInfoFlags = niifWarning | niifNoSound
	}
	return shellNotify(nimModify, &nid)
}

// Confirm shows the box with Title and Detail as one text; false when another box or a menu is open.
func (h *winHost) Confirm(q Question) bool {
	if h.modalOpen {
		return false
	}
	h.modalOpen = true
	procSetForegroundWindow.Call(h.hwnd)
	answer := messageBox(h.hwnd, q.Title+" "+q.Detail, balloonTitle)
	h.modalOpen = false
	return answer == idYes
}

func (h *winHost) Quit() {
	procDestroyWindow.Call(h.hwnd)
}

func (h *winHost) createWindow(id string) error {
	hInst := getModuleHandle()
	class, err := windows.UTF16PtrFromString("SftpxTrayWnd")
	if err != nil {
		return err
	}
	wc := wndClassEx{Size: uint32(unsafe.Sizeof(wndClassEx{})), WndProc: wndProcCallback, Instance: hInst, ClassName: class}
	if r, _, e := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
		return fmt.Errorf("RegisterClassExW: %v", e)
	}
	title, err := windows.UTF16PtrFromString("sftpx-tray" + id)
	if err != nil {
		return err
	}
	hwnd, _, e := procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(title)),
		wsOverlapped, 0, 0, 0, 0, 0, 0, hInst, 0)
	if hwnd == 0 {
		return fmt.Errorf("CreateWindowExW: %v", e)
	}
	h.hwnd = hwnd
	return nil
}

func registerMessage(name string) uint32 {
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0
	}
	r, _, _ := procRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(p)))
	return uint32(r)
}

// makeIcons creates the 8 icons (4 levels, 16 and 32 pixels); the size follows the system's small icon size.
func (h *winHost) makeIcons() error {
	if systemMetric(smCxSmIcon) >= 24 {
		h.sizeIdx = 1
	}
	for l := range h.icons {
		for s, px := range []int{16, 32} {
			bits := trayicon.IconImage(trayicon.Render(trayicon.Level(l), px))
			hicon, _, e := procCreateIconFromResourceEx.Call(uintptr(unsafe.Pointer(&bits[0])), uintptr(len(bits)),
				1, iconVersion, uintptr(px), uintptr(px), lrDefaultColor)
			if hicon == 0 {
				return fmt.Errorf("CreateIconFromResourceEx: %v", e)
			}
			h.icons[l][s] = hicon
		}
	}
	return nil
}

func (h *winHost) loop() {
	var m winMsg
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			return
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
}

// wndProc is the window procedure. Every Win32 call of the tray happens on the thread that runs it.
func wndProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	h := app
	if h == nil || h.ctl == nil {
		return defWindowProc(hwnd, msg, wParam, lParam)
	}
	if h.tbCreated != 0 && uint32(msg) == h.tbCreated {
		h.ctl.IconLost()
		return 0
	}
	switch uint32(msg) {
	case msgIcon:
		switch uint32(lParam & 0xffff) {
		case ninSelect, ninKeySelect, wmContextMenu:
			h.showMenu(int32(int16(wParam&0xffff)), int32(int16((wParam>>16)&0xffff)))
		}
		return 0
	case msgRefresh:
		h.ctl.OnRefresh()
		return 0
	case msgJob, msgBalloon:
		h.ctl.OnJob()
		return 0
	case wmCommand:
		if act, ok := h.ctl.Shown().Find(int(wParam & 0xffff)); ok {
			h.ctl.Dispatch(act)
		}
		return 0
	case wmQueryEnd:
		return 1
	case wmEndSession:
		if wParam != 0 {
			procDestroyWindow.Call(hwnd)
		}
		return 0
	case wmClose:
		procDestroyWindow.Call(hwnd)
		return 0
	case wmDestroy:
		h.RemoveIcon()
		procPostQuitMessage.Call(0)
		return 0
	}
	return defWindowProc(hwnd, msg, wParam, lParam)
}

func defWindowProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	r, _, _ := procDefWindowProcW.Call(hwnd, msg, wParam, lParam)
	return r
}

// showMenu opens the popup of the menu the user sees; left and right click both open it.
func (h *winHost) showMenu(x, y int32) {
	if h.menuOpen || h.modalOpen || h.ctl.Shown() == nil {
		return
	}
	h.menuOpen = true
	defer func() { h.menuOpen = false }()
	m := h.ctl.Shown()
	hmenu := buildMenu(m.Items)
	procSetForegroundWindow.Call(h.hwnd)
	cmd, _, _ := procTrackPopupMenu.Call(hmenu, tpmReturnCmd|tpmRightButton|tpmNoNotify,
		uintptr(x), uintptr(y), 0, h.hwnd, 0)
	postMessage(h.hwnd, wmNull, 0, 0)
	procDestroyMenu.Call(hmenu)
	if act, ok := m.Find(int(cmd)); cmd != 0 && ok {
		h.ctl.Dispatch(act)
	}
}

func messageBox(hwnd uintptr, text, caption string) int {
	t, _ := windows.UTF16PtrFromString(text)
	c, _ := windows.UTF16PtrFromString(caption)
	r, _, _ := procMessageBoxW.Call(hwnd, uintptr(unsafe.Pointer(t)), uintptr(unsafe.Pointer(c)),
		mbYesNo|mbIconQuestion|mbTopmost|mbSetForeground)
	return int(r)
}

func buildMenu(items []traymodel.Item) uintptr {
	h, _, _ := procCreatePopupMenu.Call()
	for _, it := range items {
		switch {
		case it.Sep:
			procAppendMenuW.Call(h, mfSeparator, 0, 0)
		case len(it.Sub) > 0:
			flags := uintptr(mfPopup | mfString)
			if !it.Enabled {
				flags |= mfGrayed
			}
			t, _ := windows.UTF16PtrFromString(it.Text)
			procAppendMenuW.Call(h, flags, buildMenu(it.Sub), uintptr(unsafe.Pointer(t)))
		default:
			flags := uintptr(mfString)
			if !it.Enabled {
				flags |= mfGrayed
			}
			t, _ := windows.UTF16PtrFromString(it.Text)
			procAppendMenuW.Call(h, flags, uintptr(it.ID), uintptr(unsafe.Pointer(t)))
		}
	}
	return h
}
