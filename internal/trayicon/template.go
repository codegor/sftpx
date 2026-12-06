package trayicon

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"math"
)

// The menu-bar template image is 48 by 36 pixels: rows 3 to 14 of the 16 by 16 art, each art pixel as a 3 by 3 block.
const (
	templateW     = 48
	templateH     = 36
	templateScale = 3
	templateRow0  = 3
	dimmedAlpha   = 120
)

// RenderTemplate draws the level as a macOS template image: black, with the alpha channel carrying the shape.
func RenderTemplate(l Level) *image.NRGBA {
	art := artOf(l)
	img := image.NewNRGBA(image.Rect(0, 0, templateW, templateH))
	for y := 0; y < templateH; y++ {
		for x := 0; x < templateW; x++ {
			img.SetNRGBA(x, y, templatePixel(art[templateRow0+y/templateScale][x/templateScale], l))
		}
	}
	return img
}

func templatePixel(p byte, l Level) color.NRGBA {
	switch {
	case p == 'b':
		return color.NRGBA{}
	case l == None:
		return color.NRGBA{A: dimmedAlpha}
	}
	return color.NRGBA{A: 255}
}

// EncodePNG encodes img and adds a pHYs chunk right after IHDR, so the image reports its size in points at dpi
// (NSImage reads it: 48 by 36 pixels at 144 dpi are 24 by 18 points).
func EncodePNG(img *image.NRGBA, dpi int) ([]byte, error) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	raw := buf.Bytes()
	const ihdrEnd = 8 + 25
	if len(raw) < ihdrEnd || string(raw[12:16]) != "IHDR" {
		return nil, errors.New("trayicon: unexpected PNG layout")
	}
	ppm := uint32(math.Round(float64(dpi) / 0.0254))
	data := make([]byte, 9)
	binary.BigEndian.PutUint32(data[0:4], ppm)
	binary.BigEndian.PutUint32(data[4:8], ppm)
	data[8] = 1
	chunk := binary.BigEndian.AppendUint32(nil, uint32(len(data)))
	chunk = append(chunk, "pHYs"...)
	chunk = append(chunk, data...)
	chunk = binary.BigEndian.AppendUint32(chunk, crc32.ChecksumIEEE(chunk[4:]))
	out := make([]byte, 0, len(raw)+len(chunk))
	out = append(out, raw[:ihdrEnd]...)
	out = append(out, chunk...)
	return append(out, raw[ihdrEnd:]...), nil
}
