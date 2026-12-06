//go:build darwin

package tray

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"sftpx/internal/proj"
	"sftpx/internal/trayicon"
	"sftpx/internal/traymodel"
)

// The self-check of part 7, 14.4: each test is one fact the Mac layer relies on. Run on a Mac:
// sftpx.tray.test-arm64 -test.v -test.run Darwin
//
// AppKit is used on the main thread only. TestMain keeps the main goroutine on the process main thread and runs the
// tests in other goroutines; onMain hands a function to that main goroutine and waits for it.

var mainWork = make(chan func())

func TestMain(m *testing.M) {
	runtime.LockOSThread()
	done := make(chan int)
	go func() { done <- m.Run() }()
	for {
		select {
		case f := <-mainWork:
			f()
		case code := <-done:
			os.Exit(code)
		}
	}
}

// onMain runs f on the main thread and waits for it. f reports with t.Errorf: t.Fatal must not run on another goroutine.
func onMain(t *testing.T, f func()) {
	t.Helper()
	failed := make(chan any, 1)
	mainWork <- func() {
		defer func() { failed <- recover() }()
		f()
	}
	if r := <-failed; r != nil {
		t.Fatalf("panic on the main thread: %v", r)
	}
}

func loadedRuntime(t *testing.T) {
	t.Helper()
	if err := loadRuntime(); err != nil {
		t.Fatal(err)
	}
}

// newTarget registers the Go class (once) and returns an instance of it.
func newTarget(t *testing.T) objc.ID {
	t.Helper()
	loadedRuntime(t)
	if _, err := registerTarget(); err != nil {
		t.Fatal(err)
	}
	return msg0(alloc(targetClass), sel("init"))
}

func goText(s objc.ID) string {
	return objc.Send[string](s, sel("UTF8String"))
}

// fourProjects is the example of part 7, 3.1: one running, one stopped, one folder gone, one with a conflict.
func fourProjects() []proj.Info {
	return []proj.Info{
		{Name: "alpha", Path: "/Users/alex/work/alpha", State: "running", Remote: "srv:/var/www/alpha"},
		{Name: "beta", Path: "/Users/alex/work/beta", State: "stopped", Remote: "srv:/var/www/beta"},
		{Name: "old", Path: "/Users/alex/work/old", State: "missing", Remote: "srv:/var/www/old"},
		{Name: "shop", Path: "/Users/alex/work/shop", State: "problem", Remote: "srv:/var/www/shop", Conflicts: []string{"orders.db"}},
	}
}

func macMenu(infos []proj.Info) traymodel.Menu {
	return traymodel.Build(traymodel.Input{Infos: infos, HasLog: func(string) bool { return true }, Style: traymodel.StyleMac})
}

// checkItems compares an NSMenu with the items it was filled from: separators, titles, enabled state, submenus, and the
// tag, action and target of every action. It reports with t.Errorf, so it may run on the main thread.
func checkItems(t *testing.T, target, menu objc.ID, items []traymodel.Item, where string) {
	t.Helper()
	if n := msgInt64(menu, sel("numberOfItems")); n != len(items) {
		t.Errorf("%s: %d items, want %d", where, n, len(items))
		return
	}
	for i, it := range items {
		mi := msgInt(menu, sel("itemAtIndex:"), i)
		at := fmt.Sprintf("%s[%d]", where, i)
		kind := traymodel.KindOf(it)
		if kind == traymodel.KindSeparator {
			if !objc.Send[bool](mi, sel("isSeparatorItem")) {
				t.Errorf("%s: not a separator", at)
			}
			continue
		}
		if got := goText(msg0(mi, sel("title"))); got != it.Text {
			t.Errorf("%s: title %q, want %q", at, got, it.Text)
		}
		wantEnabled := kind == traymodel.KindAction || (kind == traymodel.KindSubmenu && it.Enabled)
		if got := objc.Send[bool](mi, sel("isEnabled")); got != wantEnabled {
			t.Errorf("%s: enabled %v, want %v", at, got, wantEnabled)
		}
		switch kind {
		case traymodel.KindSubmenu:
			sub := msg0(mi, sel("submenu"))
			if sub == 0 {
				t.Errorf("%s: no submenu", at)
				continue
			}
			checkItems(t, target, sub, it.Sub, at+" submenu")
		case traymodel.KindAction:
			if got := msgInt64(mi, sel("tag")); got != it.ID {
				t.Errorf("%s: tag %d, want %d", at, got, it.ID)
			}
			if msg0(mi, sel("target")) != target {
				t.Errorf("%s: target is not the Go class instance", at)
			}
			if msg0(mi, sel("action")) != objc.ID(sel("sftpxChosen:")) {
				t.Errorf("%s: action is not sftpxChosen:", at)
			}
		}
	}
}

func TestDarwinFrameworksLoad(t *testing.T) {
	loadedRuntime(t)
	if cls("NSApplication") == 0 {
		t.Fatal("NSApplication is not registered: AppKit did not load")
	}
}

func TestDarwinMainThreadReported(t *testing.T) {
	loadedRuntime(t)
	onMain(t, func() {
		if !onMainThread() {
			t.Errorf("pthread_main_np is %d on the thread that runs AppKit calls; want 1", mainNP())
		}
	})
}

func TestDarwinNSString(t *testing.T) {
	loadedRuntime(t)
	s := nsString("SFTP é\U0001F600")
	if n := msgInt64(s, sel("length")); n != 8 {
		t.Fatalf("length %d, want 8 UTF-16 units", n)
	}
	if nsString("bad\xffutf8") == 0 {
		t.Fatal("an invalid UTF-8 string gave nil")
	}
}

func TestDarwinRegisterClass(t *testing.T) {
	loadedRuntime(t)
	first, err := registerTarget()
	if err != nil {
		t.Fatal(err)
	}
	second, err := registerTarget()
	if err != nil || second != first {
		t.Fatalf("second registration: %v (same class %v)", err, second == first)
	}
	target := msg0(alloc(targetClass), sel("init"))
	for _, name := range []string{
		"applicationDidFinishLaunching:", "sftpxChosen:", "sftpxRefresh:", "sftpxJob:", "sftpxQuit:",
		"menuNeedsUpdate:", "menuWillOpen:", "menuDidClose:",
	} {
		if !objc.Send[bool](target, sel("respondsToSelector:"), uintptr(sel(name))) {
			t.Errorf("the class does not answer %s", name)
		}
	}
}

func TestDarwinCallbackRoundTrip(t *testing.T) {
	target := newTarget(t)
	fa := &fakeActions{}
	ctl := newTestController(t, &fakeHost{style: traymodel.StyleMac}, &fakeSource{}, fa, nil)
	menu := macMenu(fourProjects())
	ctl.shown = &menu
	onMain(t, func() {
		macApp = &macHost{ctl: ctl, target: target}
		item := newMenuItem("Stop", sel("sftpxChosen:"))
		msg1(item, sel("setTarget:"), target)
		msgInt(item, sel("setTag:"), 2000)
		msg1(target, sel("sftpxChosen:"), item)
	})
	macApp = nil
	waitFor(t, "the action of tag 2000", func() bool {
		fa.mu.Lock()
		defer fa.mu.Unlock()
		return len(fa.stops)+len(fa.starts) > 0
	})
	fa.mu.Lock()
	defer fa.mu.Unlock()
	if len(fa.stops) != 1 || fa.stops[0] != "/Users/alex/work/alpha" {
		t.Errorf("tag 2000 did not reach project alpha: stops %v, starts %v", fa.stops, fa.starts)
	}
}

func TestDarwinMenuWalk(t *testing.T) {
	target := newTarget(t)
	items := macMenu(fourProjects()).Items
	onMain(t, func() {
		h := &macHost{target: target}
		checkItems(t, target, h.newMenu(items), items, "menu")
	})
}

// TestDarwinMenuRefillInPlace is the path AppKit takes on every open after a change (5.5, menuNeedsUpdate:): the menu
// object stays and only its items are replaced.
func TestDarwinMenuRefillInPlace(t *testing.T) {
	target := newTarget(t)
	before := macMenu(fourProjects()).Items
	after := macMenu([]proj.Info{
		{Name: "alpha", Path: "/Users/alex/work/alpha", State: "problem", Remote: "srv:/var/www/alpha", Conflicts: []string{"orders.db"}},
		{Name: "beta", Path: "/Users/alex/work/beta", State: "running", Remote: "srv:/var/www/beta", Issues: []string{"last sync failed"}},
	}).Items
	onMain(t, func() {
		h := &macHost{target: target}
		menu := h.newMenu(before)
		h.refill(menu, after)
		checkItems(t, target, menu, after, "refilled")
		if msg0(menu, sel("delegate")) != target {
			t.Errorf("the refilled menu lost its delegate")
		}
		for i := 0; i < 10; i++ {
			h.refill(menu, after)
		}
		checkItems(t, target, menu, after, "after ten refills")
		h.refill(menu, nil)
		if n := msgInt64(menu, sel("numberOfItems")); n != 0 {
			t.Errorf("an empty refill left %d items", n)
		}
	})
}

func TestDarwinImageFromPNG(t *testing.T) {
	loadedRuntime(t)
	png, err := trayicon.EncodePNG(trayicon.RenderTemplate(trayicon.OK), 144)
	if err != nil {
		t.Fatal(err)
	}
	data := msgBytes(cls("NSData"), sel("dataWithBytes:length:"), unsafePointer(png), uint(len(png)))
	img := msg1(alloc("NSImage"), sel("initWithData:"), data)
	if img == 0 {
		t.Fatal("NSImage did not read the PNG")
	}
	size := objc.Send[struct{ W, H float64 }](img, sel("size"))
	if size.W != 24 || size.H != 18 {
		t.Errorf("size %g by %g points, want 24 by 18 (48 by 36 pixels at 144 dpi)", size.W, size.H)
	}
}

// TestDarwinWithPoolKeepsOneThread: the pool must be drained on the thread that created it (5.8). Without the lock in
// withPool the scheduler may move the goroutine between the calls; the spinning goroutines make that likely.
func TestDarwinWithPoolKeepsOneThread(t *testing.T) {
	loadedRuntime(t)
	var pthreadSelf func() uintptr
	purego.RegisterLibFunc(&pthreadSelf, purego.RTLD_DEFAULT, "pthread_self")
	stop := make(chan struct{})
	var spinners sync.WaitGroup
	for i := 0; i < 4; i++ {
		spinners.Add(1)
		go func() {
			defer spinners.Done()
			for {
				select {
				case <-stop:
					return
				default:
					runtime.Gosched()
				}
			}
		}()
	}
	defer func() {
		close(stop)
		spinners.Wait()
	}()
	withPool(func() {
		first := pthreadSelf()
		for i := 0; i < 2000; i++ {
			runtime.Gosched()
			if got := pthreadSelf(); got != first {
				t.Errorf("the goroutine of a pool moved from thread %#x to %#x", first, got)
				return
			}
		}
	})
}

// TestDarwinStatusItem needs a desktop session: run it with SFTPX_TEST_GUI=1. It creates a real status item and drives
// the refresh paths of the controller through it.
func TestDarwinStatusItem(t *testing.T) {
	if os.Getenv("SFTPX_TEST_GUI") != "1" {
		t.Skip("needs a desktop session: run with SFTPX_TEST_GUI=1")
	}
	t.Setenv("HOME", t.TempDir())
	target := newTarget(t)
	src := &fakeSource{infos: fourProjects()}
	h := &macHost{id: "gui-test", target: target}
	ctl := newController(Config{Source: src, Actions: &fakeActions{}, Interval: time.Hour, Logf: func(string, ...any) {}}, h)
	h.ctl = ctl
	t.Cleanup(ctl.Close)
	onMain(t, func() {
		macApp = h
		defer func() { macApp = nil }()
		msgInt(msg0(cls("NSApplication"), sel("sharedApplication")), sel("setActivationPolicy:"), 1)
		ctl.Start()
		if h.item == 0 {
			t.Errorf("no status item: is there a desktop session?")
			return
		}
		menu := msg0(h.item, sel("menu"))
		if menu == 0 {
			t.Errorf("the status item has no menu")
			return
		}
		checkItems(t, target, menu, ctl.shown.Items, "status menu")
		if got := goText(msg0(h.button, sel("toolTip"))); got != ctl.shown.Tooltip {
			t.Errorf("tooltip %q, want %q", got, ctl.shown.Tooltip)
		}
		for l, img := range h.images {
			if img == 0 {
				t.Errorf("no template image for level %d: the menu bar would show text", l)
			}
		}

		changed := fourProjects()
		changed[1].State = "running"
		src.set(changed)
		next := ctl.build(changed, time.Now())
		ctl.pending.Store(&next)
		ctl.OnRefresh()
		swapped := msg0(h.item, sel("menu"))
		if swapped == menu || swapped == 0 {
			t.Errorf("a change with no menu open did not swap the menu")
		}
		checkItems(t, target, swapped, next.Items, "swapped menu")

		ctl.MenuOpening()
		changed[0].State = "stopped"
		src.set(changed)
		later := ctl.build(changed, time.Now())
		ctl.pending.Store(&later)
		ctl.OnRefresh()
		if msg0(h.item, sel("menu")) != swapped {
			t.Errorf("the menu was replaced while it was open")
		}
		checkItems(t, target, swapped, next.Items, "open menu")
		msg1(target, sel("menuNeedsUpdate:"), swapped)
		checkItems(t, target, swapped, later.Items, "menu after menuNeedsUpdate:")
		ctl.MenuClosed()

		foreign := h.newMenu(next.Items)
		msg1(target, sel("menuNeedsUpdate:"), foreign)
		checkItems(t, target, swapped, later.Items, "menu after a foreign menuNeedsUpdate:")
		msg0(foreign, sel("release"))

		h.RemoveIcon()
		if h.item != 0 {
			t.Errorf("RemoveIcon left the status item")
		}
	})
}

func TestDarwinNotifyArgsRunnable(t *testing.T) {
	if _, err := exec.LookPath("osascript"); err != nil {
		t.Fatalf("osascript: %v", err)
	}
}
