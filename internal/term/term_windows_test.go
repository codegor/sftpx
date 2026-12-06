//go:build windows

package term

import (
	"testing"
	"time"
)

func TestKeyFromRecord(t *testing.T) {
	cases := []struct {
		name string
		vk   uint16
		char uint16
		want Key
		ok   bool
	}{
		{"up", 0x26, 0, Key{Kind: KeyUp}, true},
		{"down", 0x28, 0, Key{Kind: KeyDown}, true},
		{"left", 0x25, 0, Key{Kind: KeyLeft}, true},
		{"right", 0x27, 0, Key{Kind: KeyRight}, true},
		{"pgup", 0x21, 0, Key{Kind: KeyPgUp}, true},
		{"pgdn", 0x22, 0, Key{Kind: KeyPgDn}, true},
		{"home", 0x24, 0, Key{Kind: KeyHome}, true},
		{"end", 0x23, 0, Key{Kind: KeyEnd}, true},
		{"backspace", 0x08, 0x08, Key{Kind: KeyBackspace}, true},
		{"delete", 0x2e, 0, Key{Kind: KeyDelete}, true},
		{"enter", 0x0d, 0x0d, Key{Kind: KeyEnter}, true},
		{"esc", 0x1b, 0x1b, Key{Kind: KeyEsc}, true},
		{"tab", 0x09, 0x09, Key{Kind: KeyTab}, true},
		{"letter", 'J', 'j', Key{Kind: KeyRune, Rune: 'j'}, true},
		{"umlaut", 0, 'ü', Key{Kind: KeyRune, Rune: 'ü'}, true},
		{"ctrl+c", 'C', 0x03, Key{Kind: KeyCtrlC}, true},
		{"ctrl+d", 'D', 0x04, Key{Kind: KeyCtrlD}, true},
		{"ctrl+u", 'U', 0x15, Key{Kind: KeyCtrlU}, true},
		{"shift alone", 0x10, 0, Key{}, false},
		{"control char", 0, 0x07, Key{}, false},
		{"lone surrogate", 0, 0xd800, Key{}, false},
	}
	for _, c := range cases {
		got, ok := keyFromRecord(c.vk, c.char)
		if ok != c.ok || got != c.want {
			t.Errorf("%s: got %+v %v, want %+v %v", c.name, got, ok, c.want, c.ok)
		}
	}
}

func TestRawInputModeBits(t *testing.T) {
	cooked := uint32(enableLineInput | enableEchoInput | enableProcessedInput | enableMouseInput | enableQuickEditMode | enableVTInput)
	got := rawInputMode(cooked | 0x0100)
	if got&cooked != 0 {
		t.Errorf("a cooked bit is still set: %#x", got)
	}
	if got&(enableWindowInput|enableExtendedFlags) != enableWindowInput|enableExtendedFlags {
		t.Errorf("window or extended flags missing: %#x", got)
	}
	if got&0x0100 == 0 {
		t.Errorf("an unrelated bit was cleared: %#x", got)
	}
	if got := rawInputMode(enableVTInput); got != enableWindowInput|enableExtendedFlags {
		t.Errorf("VT input bit is not cleared: %#x", got)
	}
}

// fakeSource is a console with scripted batches of input records; without a batch, wait sleeps its full time.
type fakeSource struct {
	batches [][]inputRecord
}

func (f *fakeSource) wait(d time.Duration) (bool, error) {
	if len(f.batches) > 0 {
		return true, nil
	}
	time.Sleep(d)
	return false, nil
}

func (f *fakeSource) read() ([]inputRecord, error) {
	b := f.batches[0]
	f.batches = f.batches[1:]
	return b, nil
}

func keyRec(vk, char uint16, down bool) inputRecord {
	d := int32(0)
	if down {
		d = 1
	}
	return inputRecord{EventType: keyEventType, Event: keyEventRecord{KeyDown: d, VirtualKey: vk, Char: char}}
}

func TestConsoleKeysSkipsRecordsWithoutKeys(t *testing.T) {
	const focus, mouse = 0x0010, 0x0002
	src := &fakeSource{batches: [][]inputRecord{
		{{EventType: focus}, {EventType: mouse}, keyRec('A', 'a', false), keyRec('X', 'x', true)},
	}}
	c := &consoleKeys{src: src}
	k, err := c.Next(time.Second)
	if err != nil || k != (Key{Kind: KeyRune, Rune: 'x'}) {
		t.Fatalf("got %+v %v, want x", k, err)
	}
}

func TestConsoleKeysTimeoutAfterFullWait(t *testing.T) {
	src := &fakeSource{batches: [][]inputRecord{{{EventType: 0x0010}}}}
	c := &consoleKeys{src: src}
	start := time.Now()
	k, err := c.Next(120 * time.Millisecond)
	if err != nil || k.Kind != KeyNone {
		t.Fatalf("got %+v %v, want KeyNone", k, err)
	}
	if el := time.Since(start); el < 120*time.Millisecond {
		t.Errorf("KeyNone after %v, before the full wait", el)
	}
}

func TestConsoleKeysResizeEndsWaitAtOnce(t *testing.T) {
	src := &fakeSource{batches: [][]inputRecord{{{EventType: windowBufferSizeEvent}}}}
	c := &consoleKeys{src: src}
	start := time.Now()
	if k, _ := c.Next(5 * time.Second); k.Kind != KeyNone {
		t.Fatalf("got %+v, want KeyNone", k)
	}
	if time.Since(start) > time.Second {
		t.Errorf("a resize record waited %v", time.Since(start))
	}
}

func TestConsoleKeysSurrogatePair(t *testing.T) {
	src := &fakeSource{batches: [][]inputRecord{{keyRec(0, 0xd83d, true), keyRec(0, 0xde00, true)}}}
	c := &consoleKeys{src: src}
	k, _ := c.Next(time.Second)
	if k != (Key{Kind: KeyRune, Rune: 0x1f600}) {
		t.Fatalf("surrogate pair gave %+v", k)
	}
}
