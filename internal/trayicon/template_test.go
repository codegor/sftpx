package trayicon

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image/png"
	"strings"
	"testing"
)

func TestRenderTemplateSizeAndAlpha(t *testing.T) {
	for _, l := range []Level{None, OK, Warn, Bad} {
		img := RenderTemplate(l)
		if b := img.Bounds(); b.Dx() != 48 || b.Dy() != 36 {
			t.Fatalf("level %d: size %v", l, b)
		}
		for i := 0; i < len(img.Pix); i += 4 {
			if r, g, b, a := img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3]; r != 0 || g != 0 || b != 0 || (a != 0 && a != 255 && !(l == None && a == 120)) {
				t.Fatalf("level %d: pixel %d is %d,%d,%d,%d", l, i/4, r, g, b, a)
			}
		}
	}
}

func TestRenderTemplateLinePattern(t *testing.T) {
	for _, l := range []Level{OK, Warn, Bad} {
		img := RenderTemplate(l)
		var rows []string
		for y := 0; y < 36; y++ {
			var b strings.Builder
			for x := 0; x < 48; x++ {
				a := img.Pix[(y*48+x)*4+3]
				if a == 255 {
					b.WriteByte('#')
				} else {
					b.WriteByte('.')
				}
			}
			rows = append(rows, b.String())
		}
		art := artOf(l)
		for y := 0; y < 36; y++ {
			for x := 0; x < 48; x++ {
				want := art[3+y/3][x/3] != 'b'
				if got := rows[y][x] == '#'; got != want {
					t.Fatalf("level %d: pixel %d,%d differs from the art", l, x, y)
				}
			}
		}
	}
}

func TestEncodePNGRoundTripAndPHYs(t *testing.T) {
	src := RenderTemplate(OK)
	b, err := EncodePNG(src, 144)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Dx() != 48 || img.Bounds().Dy() != 36 {
		t.Fatalf("decoded size %v", img.Bounds())
	}
	var order []string
	for p := 8; p+8 <= len(b); {
		n := int(binary.BigEndian.Uint32(b[p:]))
		typ := string(b[p+4 : p+8])
		order = append(order, typ)
		if typ == "pHYs" {
			data := b[p+8 : p+8+n]
			if binary.BigEndian.Uint32(data[0:]) != 5669 || binary.BigEndian.Uint32(data[4:]) != 5669 || data[8] != 1 {
				t.Fatalf("pHYs data %v", data)
			}
			if crc32.ChecksumIEEE(b[p+4:p+8+n]) != binary.BigEndian.Uint32(b[p+8+n:]) {
				t.Fatal("pHYs CRC is wrong")
			}
		}
		p += 12 + n
	}
	if len(order) < 4 || order[0] != "IHDR" || order[1] != "pHYs" || order[len(order)-1] != "IEND" {
		t.Fatalf("chunk order %v", order)
	}
}
