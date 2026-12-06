package transport

import (
	"fmt"
	"io"
)

// chunkSize is the size of one request chunk; tests set it small to cover the framing.
var chunkSize = 1 << 20

// writeChunks sends r as "<hex length>\n<bytes>" frames and ends the list with "0\n". A nil r sends only the end mark.
func writeChunks(w io.Writer, r io.Reader) error {
	if r != nil {
		buf := make([]byte, chunkSize)
		for {
			n, err := io.ReadFull(r, buf)
			if n > 0 {
				if _, werr := fmt.Fprintf(w, "%x\n", n); werr != nil {
					return werr
				}
				if _, werr := w.Write(buf[:n]); werr != nil {
					return werr
				}
			}
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				break
			}
			if err != nil {
				return err
			}
		}
	}
	_, err := io.WriteString(w, "0\n")
	return err
}
