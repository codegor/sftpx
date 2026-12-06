//go:build windows

package term

import (
	"os"
	"sync"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/mattn/go-isatty"
	"golang.org/x/sys/windows"
)

// The console calls go through kernel32 directly: they are not all wrapped by x/sys/windows v0.28.0.
var (
	kernel32                       = windows.NewLazySystemDLL("kernel32.dll")
	procGetConsoleMode             = kernel32.NewProc("GetConsoleMode")
	procSetConsoleMode             = kernel32.NewProc("SetConsoleMode")
	procGetConsoleScreenBufferInfo = kernel32.NewProc("GetConsoleScreenBufferInfo")
	procReadConsoleInputW          = kernel32.NewProc("ReadConsoleInputW")
	procGetConsoleOutputCP         = kernel32.NewProc("GetConsoleOutputCP")
	procSetConsoleOutputCP         = kernel32.NewProc("SetConsoleOutputCP")
)

const (
	enableProcessedInput  = 0x0001
	enableLineInput       = 0x0002
	enableEchoInput       = 0x0004
	enableWindowInput     = 0x0008
	enableMouseInput      = 0x0010
	enableQuickEditMode   = 0x0040
	enableExtendedFlags   = 0x0080
	enableVTInput         = 0x0200
	enableVTProcessing    = 0x0004
	keyEventType          = 0x0001
	windowBufferSizeEvent = 0x0004
	codePageUTF8          = 65001
)

type keyEventRecord struct {
	KeyDown      int32
	RepeatCount  uint16
	VirtualKey   uint16
	VirtualScan  uint16
	Char         uint16
	ControlState uint32
}

type inputRecord struct {
	EventType uint16
	_         uint16
	Event     keyEventRecord
}

type coord struct{ X, Y int16 }

type smallRect struct{ Left, Top, Right, Bottom int16 }

type screenBufferInfo struct {
	Size       coord
	Cursor     coord
	Attributes uint16
	Window     smallRect
	MaxWindow  coord
}

// keyFromRecord maps one key-down event of the console (virtual key and character) to a key.
func keyFromRecord(vk, char uint16) (Key, bool) {
	switch vk {
	case 0x26:
		return Key{Kind: KeyUp}, true
	case 0x28:
		return Key{Kind: KeyDown}, true
	case 0x25:
		return Key{Kind: KeyLeft}, true
	case 0x27:
		return Key{Kind: KeyRight}, true
	case 0x21:
		return Key{Kind: KeyPgUp}, true
	case 0x22:
		return Key{Kind: KeyPgDn}, true
	case 0x24:
		return Key{Kind: KeyHome}, true
	case 0x23:
		return Key{Kind: KeyEnd}, true
	case 0x08:
		return Key{Kind: KeyBackspace}, true
	case 0x2e:
		return Key{Kind: KeyDelete}, true
	case 0x09:
		return Key{Kind: KeyTab}, true
	case 0x0d:
		return Key{Kind: KeyEnter}, true
	case 0x1b:
		return Key{Kind: KeyEsc}, true
	}
	switch char {
	case 0x03:
		return Key{Kind: KeyCtrlC}, true
	case 0x04:
		return Key{Kind: KeyCtrlD}, true
	case 0x15:
		return Key{Kind: KeyCtrlU}, true
	}
	if char >= 0x20 && char != 0x7f && (char < 0xd800 || char > 0xdfff) {
		return Key{Kind: KeyRune, Rune: rune(char)}, true
	}
	return Key{}, false
}

// rawInputMode is the picker's console input mode: no line, echo, processed, mouse or quick-edit input, window and
// extended flags on, and no VT input (a console that has it set sends arrows as ESC sequences, not key events).
func rawInputMode(old uint32) uint32 {
	return old&^(enableLineInput|enableEchoInput|enableProcessedInput|enableMouseInput|enableQuickEditMode|enableVTInput) |
		enableWindowInput | enableExtendedFlags
}

// recordSource is the console input: wait reports whether input is waiting within d (false is the timeout).
type recordSource interface {
	wait(d time.Duration) (bool, error)
	read() ([]inputRecord, error)
}

type consoleSource struct {
	h windows.Handle
}

func (c consoleSource) wait(d time.Duration) (bool, error) {
	ev, err := windows.WaitForSingleObject(c.h, uint32(d/time.Millisecond))
	if err != nil {
		return false, err
	}
	return ev == 0, nil
}

func (c consoleSource) read() ([]inputRecord, error) {
	return readRecords(c.h)
}

type consoleKeys struct {
	src   recordSource
	queue []Key
	high  uint16
}

func (c *consoleKeys) pop() (Key, error) {
	k := c.queue[0]
	c.queue = c.queue[1:]
	return k, nil
}

func (c *consoleKeys) fromEvent(e keyEventRecord) (Key, bool) {
	if e.KeyDown == 0 {
		return Key{}, false
	}
	ch := e.Char
	if ch >= 0xd800 && ch <= 0xdbff {
		c.high = ch
		return Key{}, false
	}
	if ch >= 0xdc00 && ch <= 0xdfff && c.high != 0 {
		r := utf16.DecodeRune(rune(c.high), rune(ch))
		c.high = 0
		return Key{Kind: KeyRune, Rune: r}, true
	}
	c.high = 0
	return keyFromRecord(e.VirtualKey, ch)
}

// Next waits for input until the deadline. Every input record signals the console (keys, focus, mouse, resize), so
// records that give no key are read and dropped and the wait goes on. A resize record ends the wait at once.
func (c *consoleKeys) Next(wait time.Duration) (Key, error) {
	if len(c.queue) > 0 {
		return c.pop()
	}
	deadline := time.Now().Add(wait)
	for {
		ready, err := c.src.wait(max(time.Until(deadline), 0))
		if err != nil {
			return Key{}, err
		}
		if !ready {
			return Key{}, nil
		}
		recs, err := c.src.read()
		if err != nil {
			return Key{}, err
		}
		resized := false
		for _, r := range recs {
			switch r.EventType {
			case windowBufferSizeEvent:
				resized = true
			case keyEventType:
				if k, ok := c.fromEvent(r.Event); ok {
					c.queue = append(c.queue, k)
				}
			}
		}
		if len(c.queue) > 0 {
			return c.pop()
		}
		if resized || !time.Now().Before(deadline) {
			return Key{}, nil
		}
	}
}

func readRecords(h windows.Handle) ([]inputRecord, error) {
	buf := make([]inputRecord, 16)
	var n uint32
	r, _, err := procReadConsoleInputW.Call(uintptr(h), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), uintptr(unsafe.Pointer(&n)))
	if r == 0 {
		return nil, err
	}
	return buf[:n], nil
}

func consoleMode(h windows.Handle) (uint32, bool) {
	var m uint32
	r, _, _ := procGetConsoleMode.Call(uintptr(h), uintptr(unsafe.Pointer(&m)))
	return m, r != 0
}

func setConsoleMode(h windows.Handle, m uint32) bool {
	r, _, _ := procSetConsoleMode.Call(uintptr(h), uintptr(m))
	return r != 0
}

func open(in, out *os.File, stty string) (*Session, error) {
	inH, outH := windows.Handle(in.Fd()), windows.Handle(out.Fd())
	inMode, ok := consoleMode(inH)
	if !ok {
		if isatty.IsCygwinTerminal(in.Fd()) {
			return openMintty(in, out, stty)
		}
		return nil, ErrNotTerminal
	}
	outMode, ok := consoleMode(outH)
	if !ok {
		return nil, ErrNotTerminal
	}
	if !setConsoleMode(inH, rawInputMode(inMode)) {
		return nil, &NoRawError{Reason: "this console cannot be put into single-key mode"}
	}
	if !setConsoleMode(outH, outMode|enableVTProcessing) {
		setConsoleMode(inH, inMode)
		return nil, &NoRawError{Reason: "this console cannot show the picker: it does not understand ANSI sequences; use --plain"}
	}
	oldCP, _, _ := procGetConsoleOutputCP.Call()
	procSetConsoleOutputCP.Call(codePageUTF8)
	cp, _, _ := procGetConsoleOutputCP.Call()

	var once sync.Once
	restore := func() {
		once.Do(func() {
			setConsoleMode(inH, inMode)
			setConsoleMode(outH, outMode)
			procSetConsoleOutputCP.Call(oldCP)
		})
	}
	size := func() (int, int) {
		var info screenBufferInfo
		r, _, _ := procGetConsoleScreenBufferInfo.Call(uintptr(outH), uintptr(unsafe.Pointer(&info)))
		if r == 0 {
			return envSize()
		}
		return int(info.Window.Right-info.Window.Left) + 1, int(info.Window.Bottom-info.Window.Top) + 1
	}
	return &Session{
		Keys:   &consoleKeys{src: consoleSource{h: inH}},
		Screen: NewANSIScreen(out, size, os.Getenv("NO_COLOR") != ""),
		Close:  restore,
		ASCII:  cp != codePageUTF8,
	}, nil
}
