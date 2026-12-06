//go:build darwin

package tray

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"runtime/debug"
	"sync"
	"syscall"

	"github.com/ebitengine/purego/objc"

	"sftpx/internal/trayicon"
	"sftpx/internal/traymodel"
)

const targetClass = "SftpxTrayTarget"

// macApp is the one tray of this process; the Objective-C methods of the target class reach it here.
var macApp *macHost

// macHost is the AppKit half of the tray. It draws what the controller decides and reports what the user chose.
type macHost struct {
	ctl        *controller
	id         string
	target     objc.ID
	app        objc.ID
	bar        objc.ID
	item       objc.ID
	button     objc.ID
	images     [4]objc.ID
	confirming bool
}

var (
	onceMu   sync.Mutex
	onceSeen = map[string]bool{}
)

func logOnceDarwin(key, format string, args ...any) {
	onceMu.Lock()
	defer onceMu.Unlock()
	if !onceSeen[key] {
		onceSeen[key] = true
		Logf(format, args...)
	}
}

// guard keeps a panic inside a callback from ending the process; the stack goes to tray.log.
func guard(name string, f func()) {
	defer func() {
		if r := recover(); r != nil {
			Logf("darwin: %s panicked: %v\n%s", name, r, debug.Stack())
		}
	}()
	f()
}

// runApp is the tray process: the Objective-C class, the application and the run loop. It returns only on an error
// before the loop; the loop ends through Quit, which exits the process.
func runApp(c Config) error {
	h := &macHost{id: c.ID}
	ctl := newController(c, h)
	h.ctl = ctl
	macApp = h
	Logf("darwin: AppKit loaded")
	_ = msg0(alloc("NSAutoreleasePool"), sel("init"))

	class, err := registerTarget()
	if err != nil {
		return fmt.Errorf("cannot register the Objective-C class: %v", err)
	}
	Logf("darwin: class registered (%v)", class != 0)
	h.target = msg0(alloc(targetClass), sel("init"))

	h.app = msg0(cls("NSApplication"), sel("sharedApplication"))
	msgInt(h.app, sel("setActivationPolicy:"), 1)
	msg1(h.app, sel("setDelegate:"), h.target)
	Logf("darwin: application ready")

	info := msg0(cls("NSProcessInfo"), sel("processInfo"))
	token := msgAct(info, sel("beginActivityWithOptions:reason:"), 0x00EFFFFF, nsString("sftpx tray refresh"))
	msg0(token, sel("retain"))
	Logf("darwin: app nap off")

	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	go func() {
		<-ch
		h.PostQuit()
	}()

	Logf("darwin: run loop starts")
	msg0(h.app, sel("run"))
	return nil
}

// registerTarget makes the one Go class that AppKit calls back. A second registration reuses it.
func registerTarget() (objc.Class, error) {
	if c := objc.GetClass(targetClass); c != 0 {
		return c, nil
	}
	return objc.RegisterClass(targetClass, objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
		{Cmd: sel("applicationDidFinishLaunching:"), Fn: goDidFinish},
		{Cmd: sel("sftpxChosen:"), Fn: goChosen},
		{Cmd: sel("sftpxRefresh:"), Fn: goRefresh},
		{Cmd: sel("sftpxJob:"), Fn: goJob},
		{Cmd: sel("sftpxQuit:"), Fn: goQuit},
		{Cmd: sel("menuNeedsUpdate:"), Fn: goMenuNeedsUpdate},
		{Cmd: sel("menuWillOpen:"), Fn: goMenuWillOpen},
		{Cmd: sel("menuDidClose:"), Fn: goMenuDidClose},
	})
}

func goDidFinish(self objc.ID, _ objc.SEL, note objc.ID) {
	guard("applicationDidFinishLaunching:", func() { macApp.ctl.Start() })
}

func goChosen(self objc.ID, _ objc.SEL, sender objc.ID) {
	guard("sftpxChosen:", func() { macApp.ctl.Choose(msgInt64(sender, sel("tag"))) })
}

func goRefresh(self objc.ID, _ objc.SEL, arg objc.ID) {
	guard("sftpxRefresh:", func() { macApp.ctl.OnRefresh() })
}

func goJob(self objc.ID, _ objc.SEL, arg objc.ID) {
	guard("sftpxJob:", func() { macApp.ctl.OnJob() })
}

func goQuit(self objc.ID, _ objc.SEL, arg objc.ID) {
	guard("sftpxQuit:", func() { macApp.ctl.OnQuit() })
}

func goMenuNeedsUpdate(self objc.ID, _ objc.SEL, menu objc.ID) {
	guard("menuNeedsUpdate:", func() {
		if menu != msg0(macApp.item, sel("menu")) {
			Logf("darwin: menuNeedsUpdate: unexpected menu")
			return
		}
		macApp.ctl.MenuNeedsUpdate()
	})
}

func goMenuWillOpen(self objc.ID, _ objc.SEL, menu objc.ID) {
	guard("menuWillOpen:", func() { macApp.ctl.MenuOpening() })
}

func goMenuDidClose(self objc.ID, _ objc.SEL, menu objc.ID) {
	guard("menuDidClose:", func() { macApp.ctl.MenuClosed() })
}

func (h *macHost) MenuStyle() traymodel.Style {
	return traymodel.StyleMac
}

// The Post methods run on any goroutine: they hand the work to the main thread by performSelectorOnMainThread:.
func (h *macHost) post(name string) {
	withPool(func() {
		msgPerf(h.target, sel("performSelectorOnMainThread:withObject:waitUntilDone:"), sel(name), 0, false)
	})
}

func (h *macHost) PostRefresh() { h.post("sftpxRefresh:") }
func (h *macHost) PostJob()     { h.post("sftpxJob:") }
func (h *macHost) PostQuit()    { h.post("sftpxQuit:") }

func (h *macHost) loadImages() {
	for l := range h.images {
		png, err := trayicon.EncodePNG(trayicon.RenderTemplate(trayicon.Level(l)), 144)
		if err != nil {
			logOnceDarwin("png", "could not encode the icon: %v", err)
			continue
		}
		data := msgBytes(cls("NSData"), sel("dataWithBytes:length:"), unsafePointer(png), uint(len(png)))
		img := msg1(alloc("NSImage"), sel("initWithData:"), data)
		if img == 0 {
			logOnceDarwin("image", "the icon image could not be read; the menu bar shows text")
			continue
		}
		msgBool(img, sel("setTemplate:"), true)
		h.images[l] = img
	}
}

func (h *macHost) paint(level traymodel.Level, tip string, levelChanged, tipChanged bool) {
	if levelChanged {
		img := h.images[level]
		msg1(h.button, sel("setImage:"), img)
		if img != 0 {
			msg1(h.button, sel("setTitle:"), nsString(""))
		} else {
			msg1(h.button, sel("setTitle:"), nsString(traymodel.StatusTitle(level)))
		}
	}
	if tipChanged {
		msg1(h.button, sel("setToolTip:"), nsString(tip))
	}
}

func (h *macHost) AddIcon(level traymodel.Level, tip string) bool {
	if h.item == 0 {
		bar := msg0(cls("NSStatusBar"), sel("systemStatusBar"))
		item := msgF64(bar, sel("statusItemWithLength:"), -1)
		if item == 0 {
			return false
		}
		msg0(item, sel("retain"))
		button := msg0(item, sel("button"))
		if button == 0 {
			msg1(bar, sel("removeStatusItem:"), item)
			msg0(item, sel("release"))
			return false
		}
		h.bar, h.item, h.button = bar, item, button
		h.loadImages()
		Logf("darwin: status item created")
	}
	h.paint(level, tip, true, true)
	return true
}

func (h *macHost) ModifyIcon(level traymodel.Level, tip string, levelChanged, tipChanged bool) bool {
	if h.item == 0 {
		return false
	}
	h.paint(level, tip, levelChanged, tipChanged)
	return true
}

func (h *macHost) RemoveIcon() {
	if h.item == 0 {
		return
	}
	msg1(h.bar, sel("removeStatusItem:"), h.item)
	msg0(h.item, sel("release"))
	h.item, h.button = 0, 0
}

// MenuChanged swaps in a new menu while none is open (the status item keeps the new one), or, from menuNeedsUpdate:,
// empties the menu that is about to open and fills it again.
func (h *macHost) MenuChanged(m *traymodel.Menu, inPlace bool) {
	if h.item == 0 {
		return
	}
	if inPlace {
		menu := msg0(h.item, sel("menu"))
		if menu == 0 {
			return
		}
		h.refill(menu, m.Items)
		return
	}
	menu := h.newMenu(m.Items)
	msg1(h.item, sel("setMenu:"), menu)
	msg0(menu, sel("release"))
}

// newMenu returns a menu with one reference (the caller's). setMenu: retains it and releases the menu it replaces.
func (h *macHost) newMenu(items []traymodel.Item) objc.ID {
	menu := msg1(alloc("NSMenu"), sel("initWithTitle:"), nsString(""))
	msgBool(menu, sel("setAutoenablesItems:"), false)
	msg1(menu, sel("setDelegate:"), h.target)
	h.fill(menu, items)
	return menu
}

// refill empties the menu that AppKit is about to show and fills it again; the menu object and its delegate stay.
func (h *macHost) refill(menu objc.ID, items []traymodel.Item) {
	msg0(menu, sel("removeAllItems"))
	h.fill(menu, items)
}

// fill walks the model: separators, submenus, actions (tagged with their id) and greyed lines.
func (h *macHost) fill(menu objc.ID, items []traymodel.Item) {
	for _, it := range items {
		switch traymodel.KindOf(it) {
		case traymodel.KindSeparator:
			msg1(menu, sel("addItem:"), msg0(cls("NSMenuItem"), sel("separatorItem")))
		case traymodel.KindSubmenu:
			mi := newMenuItem(it.Text, 0)
			sub := msg1(alloc("NSMenu"), sel("initWithTitle:"), nsString(""))
			msgBool(sub, sel("setAutoenablesItems:"), false)
			h.fill(sub, it.Sub)
			msg1(mi, sel("setSubmenu:"), sub)
			msg0(sub, sel("release"))
			msgBool(mi, sel("setEnabled:"), it.Enabled)
			h.add(menu, mi)
		case traymodel.KindAction:
			mi := newMenuItem(it.Text, sel("sftpxChosen:"))
			msg1(mi, sel("setTarget:"), h.target)
			msgInt(mi, sel("setTag:"), it.ID)
			msgBool(mi, sel("setEnabled:"), true)
			h.add(menu, mi)
		default:
			mi := newMenuItem(it.Text, 0)
			msgBool(mi, sel("setEnabled:"), false)
			h.add(menu, mi)
		}
	}
}

func (h *macHost) add(menu, mi objc.ID) {
	msg1(menu, sel("addItem:"), mi)
	msg0(mi, sel("release"))
}

func newMenuItem(title string, action objc.SEL) objc.ID {
	return msgItem(alloc("NSMenuItem"), sel("initWithTitle:action:keyEquivalent:"), nsString(title), action, nsString(""))
}

// ShowBalloon starts osascript for one notification; the text travels as an argument, never as script.
func (h *macHost) ShowBalloon(text string, warn bool) bool {
	cmd := exec.Command("osascript", NotifyArgs(balloonTitle, text)...)
	if err := cmd.Start(); err != nil {
		Logf("could not start the notification: %v", err)
		return false
	}
	go func() {
		if err := cmd.Wait(); err != nil {
			Logf("the notification ended with an error: %v", err)
		}
	}()
	return true
}

// Confirm shows an alert in front of the other windows. The first button (Cancel) is the default answer.
func (h *macHost) Confirm(q Question) bool {
	if h.confirming {
		return false
	}
	h.confirming = true
	defer func() { h.confirming = false }()
	msgBool(h.app, sel("activateIgnoringOtherApps:"), true)
	alert := msg0(alloc("NSAlert"), sel("init"))
	msg1(alert, sel("setMessageText:"), nsString(q.Title))
	msg1(alert, sel("setInformativeText:"), nsString(q.Detail))
	msg1(alert, sel("addButtonWithTitle:"), nsString("Cancel"))
	msg1(alert, sel("addButtonWithTitle:"), nsString(q.Yes))
	answer := msgInt64(alert, sel("runModal"))
	msg0(alert, sel("release"))
	return answer == 1001
}

// Quit ends the process: the icon and the pid file go first. The watches are separate processes and keep running.
func (h *macHost) Quit() {
	h.ctl.Close()
	h.RemoveIcon()
	RemovePid(h.id)
	os.Exit(0)
}
