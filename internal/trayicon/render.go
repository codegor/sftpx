// Package trayicon draws the tray icon in code: a coloured square with the word SFTP, plus a line under it whose
// pattern says the level without colour (for people who cannot tell the colours apart).
package trayicon

import (
	"fmt"
	"image"
	"image/color"
)

// Level has the same numbers as traymodel.Level (0 none, 1 ok, 2 warn, 3 bad); the caller converts.
type Level int

const (
	None Level = iota
	OK
	Warn
	Bad
)

var backgrounds = [...]color.NRGBA{
	None: {0x80, 0x80, 0x80, 0xff},
	OK:   {0x2E, 0x9E, 0x4F, 0xff},
	Warn: {0xE0, 0xA1, 0x00, 0xff},
	Bad:  {0xD6, 0x3B, 0x3B, 0xff},
}

var (
	white = color.NRGBA{0xff, 0xff, 0xff, 0xff}
	dark  = color.NRGBA{0x1B, 0x1B, 0x1B, 0xff}
)

// glyphs are the 3 by 5 letters of SFTP; each row is three bits, the left bit is the first column.
var glyphs = map[rune][5]uint8{
	'S': {0b111, 0b100, 0b111, 0b001, 0b111},
	'F': {0b111, 0b100, 0b110, 0b100, 0b100},
	'T': {0b111, 0b010, 0b010, 0b010, 0b010},
	'P': {0b111, 0b101, 0b111, 0b100, 0b100},
}

const word = "SFTP"

// Render returns the icon of a level at 16 or 32 pixels (32 is the 16 pixel art doubled). Any other size is a
// programming error and panics.
func Render(l Level, size int) *image.NRGBA {
	if size != 16 && size != 32 {
		panic(fmt.Sprintf("trayicon: unsupported size %d", size))
	}
	art := artOf(l)
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	scale := size / 16
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			img.SetNRGBA(x, y, pixelColor(art[y/scale][x/scale], l))
		}
	}
	return img
}

// Art is the 16 pixel art of a level as text: '#' text, '.' background, '-' the cue line. Tests compare it.
func Art(l Level) string {
	art := artOf(l)
	out := make([]byte, 0, 17*16)
	for _, row := range art {
		for _, p := range row {
			out = append(out, map[byte]byte{'t': '#', 'b': '.', 'c': '-'}[p])
		}
		out = append(out, '\n')
	}
	return string(out)
}

// artOf builds the 16 by 16 pixel art: 't' text, 'b' background, 'c' cue.
func artOf(l Level) [16][16]byte {
	var art [16][16]byte
	for y := range art {
		for x := range art[y] {
			art[y][x] = 'b'
		}
	}
	for i, letter := range word {
		g := glyphs[letter]
		for row := 0; row < 5; row++ {
			for col := 0; col < 3; col++ {
				if g[row]>>(2-col)&1 == 1 {
					art[4+row][i*4+col] = 't'
				}
			}
		}
	}
	for x := 1; x <= 14; x++ {
		switch l {
		case OK:
			art[12][x] = 'c'
		case Warn:
			if (x-1)%4 < 2 {
				art[12][x] = 'c'
			}
		case Bad:
			if (x-1)%2 == 0 {
				art[12][x] = 'c'
				art[13][x] = 'c'
			}
		}
	}
	return art
}

func pixelColor(p byte, l Level) color.NRGBA {
	if p == 'b' {
		return backgrounds[l]
	}
	if l == Warn {
		return dark
	}
	return white
}
