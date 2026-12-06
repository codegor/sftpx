//go:build darwin

package tray

import (
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// The Objective-C calls are typed wrappers over objc_msgSend, one per C prototype the tray uses. A wrapper with the exact
// prototype gets every argument through the normal calling convention, which the variadic objc.Send does not.
var (
	msg0     func(self objc.ID, sel objc.SEL) objc.ID
	msg1     func(self objc.ID, sel objc.SEL, a objc.ID) objc.ID
	msg2     func(self objc.ID, sel objc.SEL, a, b objc.ID) objc.ID
	msgInt   func(self objc.ID, sel objc.SEL, n int) objc.ID
	msgBool  func(self objc.ID, sel objc.SEL, b bool) objc.ID
	msgF64   func(self objc.ID, sel objc.SEL, f float64) objc.ID
	msgItem  func(self objc.ID, sel objc.SEL, title objc.ID, action objc.SEL, key objc.ID) objc.ID
	msgPerf  func(self objc.ID, sel objc.SEL, perf objc.SEL, arg objc.ID, wait bool)
	msgAct   func(self objc.ID, sel objc.SEL, opts uint64, reason objc.ID) objc.ID
	msgInt64 func(self objc.ID, sel objc.SEL) int
	msgBytes func(self objc.ID, sel objc.SEL, p unsafe.Pointer, n uint) objc.ID
	msgCStr  func(self objc.ID, sel objc.SEL, s string) objc.ID
	mainNP   func() int32
)

var (
	selMu    sync.Mutex
	selCache = map[string]objc.SEL{}
)

// loadRuntime opens AppKit and Foundation and binds the wrappers. The error text names the library that failed.
func loadRuntime() error {
	for _, lib := range []string{"/System/Library/Frameworks/Foundation.framework/Foundation", "/System/Library/Frameworks/AppKit.framework/AppKit"} {
		if _, err := purego.Dlopen(lib, purego.RTLD_NOW|purego.RTLD_GLOBAL); err != nil {
			return &loadError{lib: lib, err: err}
		}
	}
	objcLib, err := purego.Dlopen("/usr/lib/libobjc.A.dylib", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return &loadError{lib: "libobjc", err: err}
	}
	send, err := purego.Dlsym(objcLib, "objc_msgSend")
	if err != nil {
		return &loadError{lib: "objc_msgSend", err: err}
	}
	purego.RegisterFunc(&msg0, send)
	purego.RegisterFunc(&msg1, send)
	purego.RegisterFunc(&msg2, send)
	purego.RegisterFunc(&msgInt, send)
	purego.RegisterFunc(&msgBool, send)
	purego.RegisterFunc(&msgF64, send)
	purego.RegisterFunc(&msgItem, send)
	purego.RegisterFunc(&msgPerf, send)
	purego.RegisterFunc(&msgAct, send)
	purego.RegisterFunc(&msgInt64, send)
	purego.RegisterFunc(&msgBytes, send)
	purego.RegisterFunc(&msgCStr, send)
	purego.RegisterLibFunc(&mainNP, purego.RTLD_DEFAULT, "pthread_main_np")
	return nil
}

type loadError struct {
	lib string
	err error
}

func (e *loadError) Error() string {
	return "cannot load AppKit: " + e.lib + ": " + e.err.Error()
}

func sel(name string) objc.SEL {
	selMu.Lock()
	defer selMu.Unlock()
	s, ok := selCache[name]
	if !ok {
		s = objc.RegisterName(name)
		selCache[name] = s
	}
	return s
}

func cls(name string) objc.ID {
	return objc.ID(objc.GetClass(name))
}

// nsString never returns nil: a nil title raises an Objective-C exception, which nothing here can catch.
func nsString(s string) objc.ID {
	s = strings.ToValidUTF8(s, "?")
	id := msgCStr(cls("NSString"), sel("stringWithUTF8String:"), s)
	if id == 0 {
		return msgCStr(cls("NSString"), sel("stringWithUTF8String:"), "?")
	}
	return id
}

// alloc returns [cls alloc] of a class name, the first half of every object this file creates.
func alloc(name string) objc.ID {
	return msg0(cls(name), sel("alloc"))
}

// withPool runs f in its own autorelease pool; every call made off the main thread goes through it. A pool belongs to
// the thread that created it, so the goroutine stays on that thread until the drain.
func withPool(f func()) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := msg0(msg0(cls("NSAutoreleasePool"), sel("alloc")), sel("init"))
	defer msg0(pool, sel("drain"))
	f()
}
