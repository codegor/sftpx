package term

import (
	"io"
	"testing"
	"time"
)

func decodeChunks(t *testing.T, chunks ...[]byte) []Key {
	t.Helper()
	kr := NewANSIKeys(&FakeInput{Chunks: chunks})
	var out []Key
	for {
		k, err := kr.Next(10 * time.Millisecond)
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		if k.Kind != KeyNone {
			out = append(out, k)
		}
	}
}

func TestDecodeKeys(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  []KeyKind
	}{
		{"arrows CSI", "\x1b[A\x1b[B\x1b[C\x1b[D", []KeyKind{KeyUp, KeyDown, KeyRight, KeyLeft}},
		{"arrows SS3", "\x1bOA\x1bOD", []KeyKind{KeyUp, KeyLeft}},
		{"arrow with modifier", "\x1b[1;5A", []KeyKind{KeyUp}},
		{"home forms", "\x1b[H\x1b[1~\x1b[7~\x1bOH", []KeyKind{KeyHome, KeyHome, KeyHome, KeyHome}},
		{"end forms", "\x1b[F\x1b[4~\x1b[8~\x1bOF", []KeyKind{KeyEnd, KeyEnd, KeyEnd, KeyEnd}},
		{"page and delete", "\x1b[5~\x1b[6~\x1b[3~", []KeyKind{KeyPgUp, KeyPgDn, KeyDelete}},
		{"enter, backspace, tab, ctrl", "\r\n\x7f\x08\t\x03\x04\x15", []KeyKind{KeyEnter, KeyEnter, KeyBackspace, KeyBackspace, KeyTab, KeyCtrlC, KeyCtrlD, KeyCtrlU}},
		{"alt key dropped", "\x1bx", nil},
		{"unknown CSI dropped", "\x1b[99zq", []KeyKind{KeyRune}},
		{"letters burst", "jjk", []KeyKind{KeyRune, KeyRune, KeyRune}},
		{"control byte dropped", "\x01a", []KeyKind{KeyRune}},
	}
	for _, c := range cases {
		got := decodeChunks(t, []byte(c.input))
		if len(got) != len(c.want) {
			t.Errorf("%s: got %d keys, want %d", c.name, len(got), len(c.want))
			continue
		}
		for i := range got {
			if got[i].Kind != c.want[i] {
				t.Errorf("%s: key %d kind %v, want %v", c.name, i, got[i].Kind, c.want[i])
			}
		}
	}
}

func TestLoneEscAfterTimeoutAndSplitSequence(t *testing.T) {
	got := decodeChunks(t, []byte{0x1b}, nil)
	if len(got) != 1 || got[0].Kind != KeyEsc {
		t.Errorf("lone ESC: %v", got)
	}
	got = decodeChunks(t, []byte{0x1b}, []byte("[A"))
	if len(got) != 1 || got[0].Kind != KeyUp {
		t.Errorf("split ESC [ A: %v", got)
	}
}

func TestUTF8RunesWholeAndSplit(t *testing.T) {
	got := decodeChunks(t, []byte("ü"), []byte("日"[:1]), []byte("日"[1:]))
	if len(got) != 2 || got[0].Rune != 'ü' || got[1].Rune != '日' {
		t.Errorf("runes: %v", got)
	}
}

func TestLeftoverAfterKey(t *testing.T) {
	kr := NewANSIKeys(&FakeInput{Chunks: [][]byte{[]byte("dy\n")}})
	k, err := kr.Next(10 * time.Millisecond)
	if err != nil || k.Rune != 'd' {
		t.Fatalf("first key %v, %v", k, err)
	}
	if left := string(kr.(*ansiKeys).Leftover()); left != "y\n" {
		t.Errorf("leftover %q, want %q", left, "y\n")
	}
}
