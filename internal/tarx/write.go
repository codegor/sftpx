package tarx

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"os"
	"time"
)

type File struct {
	Path  string
	Local string
	Size  int64
	Mtime int64
}

type Progress struct {
	OnBytes func(n int64)
	OnFile  func(f File, sent bool)
}

type LocalErr struct {
	Path string
	Err  error
}

type ErrChanged struct {
	Path string
}

func (e *ErrChanged) Error() string {
	return "changed while being sent: " + e.Path
}

// WriteStream writes one tar entry per file, in order, and closes the archive. A file that cannot be
// opened is reported in the returned list and skipped. A file that shrank stops the stream.
func WriteStream(w io.Writer, files []File, p Progress) ([]LocalErr, error) {
	tw := tar.NewWriter(w)
	var skipped []LocalErr
	for _, f := range files {
		fh, err := os.Open(f.Local)
		if err != nil {
			skipped = append(skipped, LocalErr{Path: f.Path, Err: err})
			if p.OnFile != nil {
				p.OnFile(f, false)
			}
			continue
		}
		hdr := &tar.Header{
			Typeflag: tar.TypeReg,
			Name:     f.Path,
			Size:     f.Size,
			Mode:     0o644,
			ModTime:  time.Unix(f.Mtime, 0),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			fh.Close()
			return skipped, err
		}
		n, err := io.Copy(&countWriter{w: tw, on: p.OnBytes}, io.LimitReader(fh, f.Size))
		fh.Close()
		if err != nil {
			if errors.Is(err, tar.ErrWriteTooLong) {
				return skipped, fmt.Errorf("%s: %w", f.Path, err)
			}
			return skipped, err
		}
		if n < f.Size {
			return skipped, &ErrChanged{Path: f.Path}
		}
		if p.OnFile != nil {
			p.OnFile(f, true)
		}
	}
	return skipped, tw.Close()
}

type countWriter struct {
	w  io.Writer
	on func(int64)
}

func (c *countWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	if n > 0 && c.on != nil {
		c.on(int64(n))
	}
	return n, err
}
