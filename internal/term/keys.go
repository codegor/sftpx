package term

import (
	"io"
	"time"
	"unicode/utf8"
)

type KeyKind uint8

const (
	KeyNone KeyKind = iota
	KeyRune
	KeyEnter
	KeyEsc
	KeyUp
	KeyDown
	KeyLeft
	KeyRight
	KeyPgUp
	KeyPgDn
	KeyHome
	KeyEnd
	KeyBackspace
	KeyDelete
	KeyTab
	KeyCtrlC
	KeyCtrlD
	KeyCtrlU
)

type Key struct {
	Kind KeyKind
	Rune rune
}

type KeyReader interface {
	// Next waits at most wait for one key. A timeout gives KeyNone; io.EOF means the input is closed.
	Next(wait time.Duration) (Key, error)
}

const escTimeout = 50 * time.Millisecond

type ansiKeys struct {
	in  Input
	buf []byte
}

// NewANSIKeys decodes VT input bytes (Linux terminals, mintty) into keys.
func NewANSIKeys(in Input) KeyReader {
	return &ansiKeys{in: in}
}

// Leftover returns the bytes that were read but not decoded yet.
func (a *ansiKeys) Leftover() []byte {
	return append([]byte(nil), a.buf...)
}

type decodeState uint8

const (
	stNeed decodeState = iota
	stDone
	stDrop
)

func (a *ansiKeys) Next(wait time.Duration) (Key, error) {
	deadline := time.Now().Add(wait)
	for {
		k, n, st := decodeOne(a.buf)
		switch st {
		case stDone:
			a.buf = a.buf[n:]
			return k, nil
		case stDrop:
			a.buf = a.buf[n:]
			continue
		}
		partial := len(a.buf) > 0
		w := time.Until(deadline)
		if partial {
			w = escTimeout
		}
		if w < 0 {
			w = 0
		}
		data, err := a.in.Read(w)
		if len(data) > 0 {
			a.buf = append(a.buf, data...)
			continue
		}
		if err != nil {
			return Key{}, err
		}
		if !partial {
			return Key{}, nil
		}
		if len(a.buf) == 1 && a.buf[0] == 0x1b {
			a.buf = nil
			return Key{Kind: KeyEsc}, nil
		}
		a.buf = nil
	}
}

// decodeOne reads the first key of buf: the key, how many bytes it used, and whether it is complete.
func decodeOne(buf []byte) (Key, int, decodeState) {
	if len(buf) == 0 {
		return Key{}, 0, stNeed
	}
	b := buf[0]
	switch {
	case b == 0x1b:
		return decodeEsc(buf)
	case b == '\r' || b == '\n':
		return Key{Kind: KeyEnter}, 1, stDone
	case b == 0x7f || b == 0x08:
		return Key{Kind: KeyBackspace}, 1, stDone
	case b == '\t':
		return Key{Kind: KeyTab}, 1, stDone
	case b == 0x03:
		return Key{Kind: KeyCtrlC}, 1, stDone
	case b == 0x04:
		return Key{Kind: KeyCtrlD}, 1, stDone
	case b == 0x15:
		return Key{Kind: KeyCtrlU}, 1, stDone
	case b < 0x20:
		return Key{}, 1, stDrop
	case b < 0x80:
		return Key{Kind: KeyRune, Rune: rune(b)}, 1, stDone
	}
	if !utf8.FullRune(buf) {
		return Key{}, 0, stNeed
	}
	r, n := utf8.DecodeRune(buf)
	if r == utf8.RuneError && n == 1 {
		return Key{}, 1, stDrop
	}
	return Key{Kind: KeyRune, Rune: r}, n, stDone
}

func decodeEsc(buf []byte) (Key, int, decodeState) {
	if len(buf) < 2 {
		return Key{}, 0, stNeed
	}
	switch buf[1] {
	case 'O':
		if len(buf) < 3 {
			return Key{}, 0, stNeed
		}
		if k, ok := letterKey(buf[2]); ok {
			return Key{Kind: k}, 3, stDone
		}
		return Key{}, 3, stDrop
	case '[':
	default:
		if buf[1] < 0x20 {
			return Key{Kind: KeyEsc}, 1, stDone
		}
		return Key{}, 2, stDrop
	}
	j := 2
	for j < len(buf) && (buf[j] < 0x40 || buf[j] > 0x7e) {
		j++
	}
	if j >= len(buf) {
		return Key{}, 0, stNeed
	}
	final := buf[j]
	if final == '~' {
		return tildeKey(buf[2:j]), j + 1, stDone
	}
	if k, ok := letterKey(final); ok {
		return Key{Kind: k}, j + 1, stDone
	}
	return Key{}, j + 1, stDrop
}

func letterKey(c byte) (KeyKind, bool) {
	switch c {
	case 'A':
		return KeyUp, true
	case 'B':
		return KeyDown, true
	case 'C':
		return KeyRight, true
	case 'D':
		return KeyLeft, true
	case 'H':
		return KeyHome, true
	case 'F':
		return KeyEnd, true
	}
	return KeyNone, false
}

func tildeKey(params []byte) Key {
	num := 0
	for _, c := range params {
		if c == ';' {
			break
		}
		if c < '0' || c > '9' {
			return Key{}
		}
		num = num*10 + int(c-'0')
	}
	switch num {
	case 1, 7:
		return Key{Kind: KeyHome}
	case 4, 8:
		return Key{Kind: KeyEnd}
	case 3:
		return Key{Kind: KeyDelete}
	case 5:
		return Key{Kind: KeyPgUp}
	case 6:
		return Key{Kind: KeyPgDn}
	}
	return Key{}
}

// Input hands out the bytes available within wait, at most 64 per call. An empty result is a timeout.
type Input interface {
	Read(wait time.Duration) ([]byte, error)
}

// FakeInput gives scripted chunks, one per Read; an empty chunk is a timeout; then io.EOF.
type FakeInput struct {
	Chunks [][]byte
}

func (f *FakeInput) Read(wait time.Duration) ([]byte, error) {
	if len(f.Chunks) == 0 {
		return nil, io.EOF
	}
	c := f.Chunks[0]
	f.Chunks = f.Chunks[1:]
	return c, nil
}
