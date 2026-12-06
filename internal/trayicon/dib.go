package trayicon

import (
	"encoding/binary"
	"image"
)

const bitmapInfoHeaderSize = 40

// IconImage is the "icon image" form that CreateIconFromResourceEx takes with fIcon TRUE: a BITMAPINFOHEADER whose
// height is twice the image height (XOR and AND parts), the 32 bit XOR bitmap bottom row first, then an all-zero
// 1 bit AND mask with rows padded to 4 bytes.
func IconImage(img *image.NRGBA) []byte {
	size := img.Bounds().Dx()
	maskRow := ((size + 31) / 32) * 4
	out := make([]byte, bitmapInfoHeaderSize+size*size*4+size*maskRow)
	binary.LittleEndian.PutUint32(out[0:], bitmapInfoHeaderSize)
	binary.LittleEndian.PutUint32(out[4:], uint32(size))
	binary.LittleEndian.PutUint32(out[8:], uint32(2*size))
	binary.LittleEndian.PutUint16(out[12:], 1)
	binary.LittleEndian.PutUint16(out[14:], 32)
	off := bitmapInfoHeaderSize
	for y := size - 1; y >= 0; y-- {
		for x := 0; x < size; x++ {
			c := img.NRGBAAt(img.Bounds().Min.X+x, img.Bounds().Min.Y+y)
			out[off], out[off+1], out[off+2], out[off+3] = c.B, c.G, c.R, 0xff
			off += 4
		}
	}
	return out
}
