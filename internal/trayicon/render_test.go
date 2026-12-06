package trayicon

import (
	"encoding/binary"
	"image/color"
	"math"
	"strings"
	"testing"
)

func TestRenderSizes(t *testing.T) {
	for _, size := range []int{16, 32} {
		img := Render(OK, size)
		if b := img.Bounds(); b.Dx() != size || b.Dy() != size {
			t.Fatalf("size %d gave %v", size, b)
		}
	}
}

func TestRenderUnknownSizePanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("size 20 did not panic")
		}
	}()
	Render(OK, 20)
}

func artRows(l Level) []string {
	return strings.Split(strings.TrimRight(Art(l), "\n"), "\n")
}

func TestArtGolden(t *testing.T) {
	want := []string{
		"................",
		"................",
		"................",
		"................",
		"###.###.###.###.",
		"#...#....#..#.#.",
		"###.##...#..###.",
		"..#.#....#..#...",
		"###.#....#..#...",
		"................",
		"................",
		"................",
		".--------------.",
		"................",
		"................",
		"................",
	}
	got := artRows(OK)
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("row %d:\n got %q\nwant %q", i, got[i], want[i])
		}
	}
}

func TestArtCueShapes(t *testing.T) {
	if r := artRows(Warn)[12]; r != ".--..--..--..--." {
		t.Fatalf("warn cue = %q", r)
	}
	bad := artRows(Bad)
	if bad[12] != ".-.-.-.-.-.-.-.." || bad[13] != ".-.-.-.-.-.-.-.." {
		t.Fatalf("bad cue rows = %q %q", bad[12], bad[13])
	}
	if strings.Contains(strings.Join(artRows(None), ""), "-") {
		t.Fatal("none has a cue")
	}
}

func TestColoursAndContrast(t *testing.T) {
	seen := map[color.NRGBA]bool{}
	for _, l := range []Level{None, OK, Warn, Bad} {
		bg := backgrounds[l]
		if seen[bg] {
			t.Fatalf("background of level %d repeats", l)
		}
		seen[bg] = true
		text := white
		if l == Warn {
			text = dark
		}
		if r := contrast(text, bg); r < 3 {
			t.Fatalf("level %d contrast %.2f below 3", l, r)
		}
	}
	if dark == white || backgrounds[Warn] == backgrounds[OK] {
		t.Fatal("warn colours are not distinct")
	}
}

func contrast(a, b color.NRGBA) float64 {
	la, lb := luminance(a), luminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

func luminance(c color.NRGBA) float64 {
	ch := func(v uint8) float64 {
		x := float64(v) / 255
		if x <= 0.03928 {
			return x / 12.92
		}
		return math.Pow((x+0.055)/1.055, 2.4)
	}
	return 0.2126*ch(c.R) + 0.7152*ch(c.G) + 0.0722*ch(c.B)
}

func TestIconImageLayout(t *testing.T) {
	for _, size := range []int{16, 32} {
		img := Render(Bad, size)
		b := IconImage(img)
		maskRow := ((size + 31) / 32) * 4
		if want := 40 + size*size*4 + size*maskRow; len(b) != want {
			t.Fatalf("size %d: %d bytes, want %d", size, len(b), want)
		}
		if binary.LittleEndian.Uint32(b[0:]) != 40 || binary.LittleEndian.Uint32(b[4:]) != uint32(size) ||
			binary.LittleEndian.Uint32(b[8:]) != uint32(2*size) || binary.LittleEndian.Uint16(b[14:]) != 32 {
			t.Fatalf("header fields wrong: % x", b[:40])
		}
		bottom := img.NRGBAAt(0, size-1)
		if b[40] != bottom.B || b[41] != bottom.G || b[42] != bottom.R {
			t.Fatal("first pixel row is not the bottom row of the image")
		}
		for _, v := range b[40+size*size*4:] {
			if v != 0 {
				t.Fatal("AND mask is not all zero")
			}
		}
	}
}

func TestThirtyTwoIsSixteenDoubled(t *testing.T) {
	small := Render(Warn, 16)
	big := Render(Warn, 32)
	for y := 0; y < 32; y++ {
		for x := 0; x < 32; x++ {
			if big.NRGBAAt(x, y) != small.NRGBAAt(x/2, y/2) {
				t.Fatalf("pixel %d,%d differs", x, y)
			}
		}
	}
}
