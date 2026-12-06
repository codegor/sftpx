//go:build windows

package tray

import (
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"sftpx/internal/proj"
	"sftpx/internal/trayicon"
	"sftpx/internal/traymodel"
)

const (
	batchLimit   = 4
	balloonTitle = "SFTP for Claude Code"
)

// app is the one tray of this process; the window procedure is a plain function, so it reaches the state here.
var app *trayApp

type trayApp struct {
	cfg       Config
	hwnd      uintptr
	tbCreated uint32
	sizeIdx   int
	icons     [4][2]uintptr
	hasIcon   bool
	lastLevel traymodel.Level
	lastTip   string
	iconAdds  int
	shown     *traymodel.Menu
	pending   atomic.Pointer[traymodel.Menu]
	busy      busyMarks
	menuOpen  bool
	modalOpen bool
	qmu       sync.Mutex
	queue     []balloon
	shownTxt  []string
	dumpKey   string
	wake      chan struct{}
	omu       sync.Mutex
	once      map[string]bool
}

// Run is the tray: one icon, one menu, refreshed from the project states until Exit. It returns ErrAlreadyRunning
// when another tray of this session holds the mutex.
func Run(c Config) (err error) {
	runtime.LockOSThread()
	if c.Logf == nil {
		c.Logf = Logf
	}
	if c.Interval <= 0 {
		c.Interval = 2 * time.Second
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

	a := &trayApp{cfg: c, wake: make(chan struct{}, 1), once: map[string]bool{}, shownTxt: []string{}}
	app = a
	defer func() {
		if r := recover(); r != nil {
			c.Logf("the tray stopped by a panic: %v\n%s", r, debug.Stack())
			a.removeIcon()
			err = fmt.Errorf("tray panic: %v", r)
		}
		RemovePid(c.ID)
	}()

	if err := a.createWindow(); err != nil {
		return err
	}
	a.tbCreated = registerMessage("TaskbarCreated")
	if err := a.makeIcons(); err != nil {
		return err
	}
	now := time.Now()
	infos, _ := a.snapshot(now)
	m := a.build(infos, now)
	a.pending.Store(&m)
	a.shown = &m
	a.addIcon(m)
	a.writeDump(m)
	go a.startup(infos)
	go a.worker()
	a.loop()
	a.removeIcon()
	return nil
}

func (a *trayApp) logOnce(key, format string, args ...any) {
	a.omu.Lock()
	defer a.omu.Unlock()
	if !a.once[key] {
		a.once[key] = true
		a.cfg.Logf(format, args...)
	}
}

func (a *trayApp) snapshot(now time.Time) (infos []proj.Info, ok bool) {
	defer func() {
		if r := recover(); r != nil {
			a.logOnce("snapshot", "project snapshot failed: %v", r)
			ok = false
		}
	}()
	return a.cfg.Source.Snapshot(now), true
}

func (a *trayApp) build(infos []proj.Info, now time.Time) traymodel.Menu {
	return traymodel.Build(traymodel.Input{Infos: infos, Now: now, Busy: a.busy.snapshot(), Ago: a.cfg.Ago, HasLog: a.cfg.Actions.HasLog})
}

// worker reads the project states every Interval (or when an action asks) and hands the menu to the UI thread.
func (a *trayApp) worker() {
	t := time.NewTicker(a.cfg.Interval)
	defer t.Stop()
	for {
		select {
		case <-t.C:
		case <-a.wake:
		}
		now := time.Now()
		infos, ok := a.snapshot(now)
		if !ok {
			continue
		}
		m := a.build(infos, now)
		a.pending.Store(&m)
		postMessage(a.hwnd, msgRefresh, 0, 0)
	}
}

// startup runs once, with the first snapshot: the watches that a reboot left with a stale lock are started again.
func (a *trayApp) startup(infos []proj.Info) {
	if !a.cfg.Restart {
		if hint := traymodel.RestartHint(infos); hint != "" {
			a.queueBalloon(hint, false)
		}
		return
	}
	paths := traymodel.RestartTargets(infos)
	if len(paths) == 0 {
		return
	}
	a.goBatch("Restart", paths, a.startOne, "starting", batchLimit)
}

func (a *trayApp) startOne(path string) Result {
	return a.cfg.Actions.Start(path)
}

func (a *trayApp) stopOne(path string) Result {
	return a.cfg.Actions.Stop(path)
}

// goOne runs one action in its own goroutine, never on the UI thread.
func (a *trayApp) goOne(path, word string, f func(string) Result) {
	go func() {
		a.busy.set(path, word)
		r := f(path)
		a.busy.clear(path)
		if !r.OK {
			a.logFailure(word, r)
			a.queueBalloon(failText(word, r), true)
		}
		a.done()
	}()
}

// goBatch runs f on every path (limit at a time) and ends with one balloon: a failure always, a Restart always.
func (a *trayApp) goBatch(kind string, paths []string, f func(string) Result, word string, limit int) {
	if len(paths) == 0 {
		return
	}
	go func() {
		for _, p := range paths {
			a.busy.set(p, word)
		}
		results := runBatch(paths, limit, func(p string) Result {
			r := f(p)
			a.busy.clear(p)
			return r
		})
		text, failed := traymodel.BatchSummary(kind, results)
		for _, r := range results {
			if !r.OK {
				a.logFailure(word, r)
			}
		}
		if kind == "Restart" {
			ok := 0
			for _, r := range results {
				if r.OK {
					ok++
				}
			}
			line := fmt.Sprintf("restart: %d started", ok)
			if failed {
				line += fmt.Sprintf(", %d failed", len(results)-ok)
			}
			a.cfg.Logf("%s", line)
		}
		if failed || kind == "Restart" {
			a.queueBalloon(text, failed)
		}
		a.done()
	}()
}

func (a *trayApp) logFailure(word string, r Result) {
	a.cfg.Logf("%s failed: %s: %s", word, r.Name, r.Message)
}

// failText is the balloon of a failed single action: a failed start names the project.
func failText(word string, r Result) string {
	if word == "starting" {
		return fmt.Sprintf("could not start %s: %s", r.Name, r.Message)
	}
	return r.Message
}

// done tells the UI thread and the worker that an action ended.
func (a *trayApp) done() {
	postMessage(a.hwnd, msgJob, 0, 0)
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

func (a *trayApp) queueBalloon(text string, warn bool) {
	a.qmu.Lock()
	a.queue = append(a.queue, balloon{text: text, warn: warn})
	a.qmu.Unlock()
	postMessage(a.hwnd, msgBalloon, 0, 0)
}

// flushBalloons shows the queued balloons on the UI thread; they wait while the icon is not in the notification area.
func (a *trayApp) flushBalloons() {
	if !a.hasIcon {
		return
	}
	a.qmu.Lock()
	queue := a.queue
	a.queue = nil
	a.qmu.Unlock()
	for _, b := range queue {
		a.showBalloon(b)
	}
}

func (a *trayApp) showBalloon(b balloon) {
	nid := notifyIconData{CbSize: uint32(unsafe.Sizeof(notifyIconData{})), HWnd: a.hwnd, UID: trayIconUID, UFlags: nifInfo}
	utf16Buf(nid.SzInfo[:], b.text)
	utf16Buf(nid.SzInfoTitle[:], balloonTitle)
	nid.DwInfoFlags = niifInfo | niifNoSound
	if b.warn {
		nid.DwInfoFlags = niifWarning | niifNoSound
	}
	if !shellNotify(nimModify, &nid) {
		a.cfg.Logf("could not show a balloon: %s", b.text)
		return
	}
	a.shownTxt = append(a.shownTxt, b.text)
	a.writeDump(*a.shown)
}

func (a *trayApp) iconData(level traymodel.Level, tip string) notifyIconData {
	nid := notifyIconData{CbSize: uint32(unsafe.Sizeof(notifyIconData{})), HWnd: a.hwnd, UID: trayIconUID,
		UCallbackMessage: msgIcon, HIcon: a.icons[level][a.sizeIdx]}
	utf16Buf(nid.SzTip[:], tip)
	return nid
}

// addIcon puts the icon in the notification area. It fails while Explorer has no notification area (sign-in); the
// worker then asks again every refresh.
func (a *trayApp) addIcon(m traymodel.Menu) bool {
	nid := a.iconData(m.Level, m.Tooltip)
	nid.UFlags = nifMessage | nifIcon | nifTip | nifShowTip
	if !shellNotify(nimAdd, &nid) {
		a.logOnce("notify-add", "the notification area is not ready; the tray retries every %s", a.cfg.Interval)
		return false
	}
	ver := a.iconData(m.Level, m.Tooltip)
	ver.UVersion = trayVersion
	shellNotify(nimSetVersion, &ver)
	a.hasIcon = true
	a.iconAdds++
	a.lastLevel = m.Level
	a.lastTip = m.Tooltip
	return true
}

func (a *trayApp) updateIcon(m traymodel.Menu) {
	var flags uint32
	if m.Level != a.lastLevel {
		flags |= nifIcon
	}
	if m.Tooltip != a.lastTip {
		flags |= nifTip
	}
	if flags == 0 {
		return
	}
	nid := a.iconData(m.Level, m.Tooltip)
	nid.UFlags = flags
	if shellNotify(nimModify, &nid) {
		a.lastLevel = m.Level
		a.lastTip = m.Tooltip
	}
}

func (a *trayApp) removeIcon() {
	if !a.hasIcon {
		return
	}
	nid := notifyIconData{CbSize: uint32(unsafe.Sizeof(notifyIconData{})), HWnd: a.hwnd, UID: trayIconUID}
	shellNotify(nimDelete, &nid)
	a.hasIcon = false
}

// onRefresh runs on the UI thread when the worker has a new menu: the icon and the tooltip change only when they did.
func (a *trayApp) onRefresh() {
	m := a.pending.Load()
	if m == nil {
		return
	}
	a.shown = m
	if a.hasIcon {
		a.updateIcon(*m)
	} else {
		a.addIcon(*m)
	}
	a.flushBalloons()
	a.writeDump(*m)
}

// writeDump is the test hook of part 6, 3.5: the model, the icon adds and the balloons, written when any of them changed.
func (a *trayApp) writeDump(m traymodel.Menu) {
	if a.cfg.DumpPath == "" {
		return
	}
	base := m.Dump()
	key := fmt.Sprintf("%s|%d|%d", base, a.iconAdds, len(a.shownTxt))
	if key == a.dumpKey {
		return
	}
	a.dumpKey = key
	doc := map[string]any{}
	if err := json.Unmarshal(base, &doc); err != nil {
		return
	}
	doc["iconAdds"] = a.iconAdds
	doc["balloons"] = a.shownTxt
	doc["updated"] = time.Now().Format(time.RFC3339)
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return
	}
	tmp := a.cfg.DumpPath + ".tmp"
	if err := os.WriteFile(tmp, out, 0o644); err != nil {
		return
	}
	os.Rename(tmp, a.cfg.DumpPath)
}

func (a *trayApp) createWindow() error {
	hInst := getModuleHandle()
	class, err := windows.UTF16PtrFromString("SftpxTrayWnd")
	if err != nil {
		return err
	}
	wc := wndClassEx{Size: uint32(unsafe.Sizeof(wndClassEx{})), WndProc: wndProcCallback, Instance: hInst, ClassName: class}
	if r, _, e := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
		return fmt.Errorf("RegisterClassExW: %v", e)
	}
	title, err := windows.UTF16PtrFromString("sftpx-tray" + a.cfg.ID)
	if err != nil {
		return err
	}
	hwnd, _, e := procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(title)),
		wsOverlapped, 0, 0, 0, 0, 0, 0, hInst, 0)
	if hwnd == 0 {
		return fmt.Errorf("CreateWindowExW: %v", e)
	}
	a.hwnd = hwnd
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
func (a *trayApp) makeIcons() error {
	if systemMetric(smCxSmIcon) >= 24 {
		a.sizeIdx = 1
	}
	for l := range a.icons {
		for s, px := range []int{16, 32} {
			bits := trayicon.IconImage(trayicon.Render(trayicon.Level(l), px))
			h, _, e := procCreateIconFromResourceEx.Call(uintptr(unsafe.Pointer(&bits[0])), uintptr(len(bits)),
				1, iconVersion, uintptr(px), uintptr(px), lrDefaultColor)
			if h == 0 {
				return fmt.Errorf("CreateIconFromResourceEx: %v", e)
			}
			a.icons[l][s] = h
		}
	}
	return nil
}

func (a *trayApp) loop() {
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
	a := app
	if a == nil {
		return defWindowProc(hwnd, msg, wParam, lParam)
	}
	if a.tbCreated != 0 && uint32(msg) == a.tbCreated {
		a.hasIcon = false
		a.addIcon(*a.shown)
		a.writeDump(*a.shown)
		return 0
	}
	switch uint32(msg) {
	case msgIcon:
		switch uint32(lParam & 0xffff) {
		case ninSelect, ninKeySelect, wmContextMenu:
			a.showMenu(int32(int16(wParam&0xffff)), int32(int16((wParam>>16)&0xffff)))
		}
		return 0
	case msgRefresh:
		a.onRefresh()
		return 0
	case msgJob, msgBalloon:
		a.flushBalloons()
		return 0
	case wmCommand:
		if act, ok := a.shown.Find(int(wParam & 0xffff)); ok {
			a.dispatch(act)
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
		a.removeIcon()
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
func (a *trayApp) showMenu(x, y int32) {
	if a.menuOpen || a.modalOpen || a.shown == nil {
		return
	}
	a.menuOpen = true
	defer func() { a.menuOpen = false }()
	m := a.shown
	hmenu := buildMenu(m.Items)
	procSetForegroundWindow.Call(a.hwnd)
	cmd, _, _ := procTrackPopupMenu.Call(hmenu, tpmReturnCmd|tpmRightButton|tpmNoNotify,
		uintptr(x), uintptr(y), 0, a.hwnd, 0)
	postMessage(a.hwnd, wmNull, 0, 0)
	procDestroyMenu.Call(hmenu)
	if act, ok := m.Find(int(cmd)); cmd != 0 && ok {
		a.dispatch(act)
	}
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

// dispatch runs the action of a chosen menu item. Stop all asks first; everything else runs on its own goroutine.
func (a *trayApp) dispatch(act traymodel.Action) {
	switch act.Kind {
	case traymodel.ActStart:
		a.goOne(act.Path, "starting", a.startOne)
	case traymodel.ActStop:
		a.goOne(act.Path, "stopping", a.stopOne)
	case traymodel.ActStartAll:
		a.goBatch("Start all", a.shown.StartAll, a.startOne, "starting", batchLimit)
	case traymodel.ActStopAll:
		a.stopAll()
	case traymodel.ActDashboard:
		go a.openDashboard()
	case traymodel.ActOpenLog:
		go a.openLog(act.Path)
	case traymodel.ActExit:
		procDestroyWindow.Call(a.hwnd)
	}
}

func (a *trayApp) stopAll() {
	paths := append([]string(nil), a.shown.StopAll...)
	if len(paths) == 0 {
		return
	}
	if !a.cfg.AssumeYes {
		if a.modalOpen {
			return
		}
		a.modalOpen = true
		procSetForegroundWindow.Call(a.hwnd)
		text := fmt.Sprintf("Stop %d running watch(es)? Changes you make while they are stopped are not sent.", len(paths))
		answer := messageBox(a.hwnd, text, balloonTitle)
		a.modalOpen = false
		if answer != idYes {
			return
		}
	}
	a.goBatch("Stop all", paths, a.stopOne, "stopping", len(paths))
}

func messageBox(hwnd uintptr, text, caption string) int {
	t, _ := windows.UTF16PtrFromString(text)
	c, _ := windows.UTF16PtrFromString(caption)
	r, _, _ := procMessageBoxW.Call(hwnd, uintptr(unsafe.Pointer(t)), uintptr(unsafe.Pointer(c)),
		mbYesNo|mbIconQuestion|mbTopmost|mbSetForeground)
	return int(r)
}

func (a *trayApp) openDashboard() {
	if err := a.cfg.Actions.OpenDashboard(); err != nil {
		a.queueBalloon("could not open the dashboard: "+err.Error(), true)
	}
	a.done()
}

func (a *trayApp) openLog(path string) {
	if err := a.cfg.Actions.OpenLog(path); err != nil {
		a.queueBalloon("could not open the log: "+err.Error(), true)
	}
	a.done()
}
