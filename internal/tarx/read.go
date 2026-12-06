package tarx

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

type Want struct {
	Size  int64
	Mtime float64
}

type Got struct {
	Path  string
	Size  int64
	Mtime float64
}

type WriteErr struct {
	Path string
	Err  error
}

type ReadProgress struct {
	OnBytes func(n int64)
	OnFile  func(g Got)
}

var ErrInvalidName = errors.New("Windows cannot create this name")

var errCut = errors.New("the stream was cut before its end")

// Extract writes the members of r whose names are keys of want. Any other member is skipped.
// A local error on one file is collected and the next member is read. A broken stream is the
// returned error, and the file it broke is removed.
func Extract(r io.Reader, root string, want map[string]Want, goos string, p ReadProgress) ([]Got, []WriteErr, error) {
	var got []Got
	var errs []WriteErr
	src := &cutWatch{r: r}
	tr := tar.NewReader(src)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			if src.cut() {
				return got, errs, errCut
			}
			return got, errs, nil
		}
		if err != nil {
			return got, errs, err
		}
		if h.Typeflag != tar.TypeReg && h.Typeflag != tar.TypeRegA {
			continue
		}
		if _, ok := want[h.Name]; !ok {
			continue
		}
		g, werr, serr := writeMember(tr, h, root, goos, p)
		if serr != nil {
			return got, errs, serr
		}
		if werr != nil {
			errs = append(errs, WriteErr{Path: h.Name, Err: werr})
			continue
		}
		got = append(got, g)
		if p.OnFile != nil {
			p.OnFile(g)
		}
	}
}

func writeMember(tr *tar.Reader, h *tar.Header, root, goos string, p ReadProgress) (Got, error, error) {
	name := h.Name
	if err := SafeName(name); err != nil {
		return Got{}, err, nil
	}
	if goos == "windows" {
		if err := InvalidWindowsName(name); err != nil {
			return Got{}, err, nil
		}
	}
	if err := refuseLinkedParent(root, name); err != nil {
		return Got{}, err, nil
	}
	dst := filepath.Join(root, filepath.FromSlash(name))
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Got{}, err, nil
	}
	part := filepath.Join(dir, "."+filepath.Base(dst)+".sftpx-part")
	f, err := os.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return Got{}, err, nil
	}
	rd := &readWatch{r: tr, on: p.OnBytes}
	n, copyErr := io.Copy(f, io.LimitReader(rd, h.Size))
	closeErr := f.Close()
	if rd.err != nil {
		os.Remove(part)
		return Got{}, nil, fmt.Errorf("archive ended early in %s: %w", name, rd.err)
	}
	fail := func(err error) (Got, error, error) {
		os.Remove(part)
		return Got{}, err, nil
	}
	if copyErr != nil {
		return fail(copyErr)
	}
	if closeErr != nil {
		return fail(closeErr)
	}
	if goos != "windows" {
		if err := os.Chmod(part, os.FileMode(h.Mode&0o777)); err != nil {
			return fail(err)
		}
	}
	mtime := h.ModTime
	if err := os.Chtimes(part, mtime, mtime); err != nil {
		return fail(err)
	}
	if err := os.Rename(part, dst); err != nil {
		return fail(err)
	}
	return Got{Path: name, Size: n, Mtime: float64(mtime.Unix())}, nil, nil
}

// refuseLinkedParent stops a member whose folder path runs through a symlink: MkdirAll and the
// create would follow the link and write outside root. Only the folders are checked; a link at
// the file's own name is replaced by the rename and never followed.
func refuseLinkedParent(root, name string) error {
	for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
		info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(dir)))
		if err != nil {
			return nil
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("a folder on the path is a link: %s", dir)
		}
	}
	return nil
}

// cutWatch sees the raw stream. The archive/tar reader returns io.EOF both at a clean end (the two
// zero blocks) and when the stream stops between two members, so only the raw EOF after some bytes
// tells a cut apart. A stream with no bytes at all is an empty transfer (the script sent no archive).
type cutWatch struct {
	r     io.Reader
	total int64
	eof   bool
}

func (c *cutWatch) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.total += int64(n)
	if err == io.EOF {
		c.eof = true
	}
	return n, err
}

func (c *cutWatch) cut() bool {
	return c.eof && c.total > 0
}

type readWatch struct {
	r   io.Reader
	on  func(int64)
	err error
}

func (rw *readWatch) Read(p []byte) (int, error) {
	n, err := rw.r.Read(p)
	if n > 0 && rw.on != nil {
		rw.on(int64(n))
	}
	if err != nil && err != io.EOF {
		rw.err = err
	}
	return n, err
}

// SafeName refuses names that could leave the target folder.
func SafeName(name string) error {
	switch {
	case name == "":
		return errors.New("empty name")
	case strings.HasPrefix(name, "/"), strings.HasPrefix(name, `\`):
		return fmt.Errorf("absolute name %q", name)
	case len(name) >= 2 && name[1] == ':':
		return fmt.Errorf("drive name %q", name)
	}
	for _, seg := range strings.Split(name, "/") {
		if seg == ".." {
			return fmt.Errorf("name with .. %q", name)
		}
	}
	if path.Clean(name) == "." {
		return fmt.Errorf("name %q is the folder itself", name)
	}
	return nil
}

var reservedWindows = map[string]bool{"CON": true, "PRN": true, "AUX": true, "NUL": true}

// InvalidWindowsName reports why Windows cannot hold name, or nil.
func InvalidWindowsName(name string) error {
	for _, seg := range strings.Split(name, "/") {
		if strings.ContainsAny(seg, `<>:"|?*\`) {
			return ErrInvalidName
		}
		for _, c := range seg {
			if c < 0x20 {
				return ErrInvalidName
			}
		}
		if strings.HasSuffix(seg, ".") || strings.HasSuffix(seg, " ") {
			return ErrInvalidName
		}
		base := strings.ToUpper(seg)
		if i := strings.IndexByte(base, '.'); i >= 0 {
			base = base[:i]
		}
		if reservedWindows[base] || isReservedCOM(base) {
			return ErrInvalidName
		}
	}
	return nil
}

func isReservedCOM(base string) bool {
	if len(base) != 4 {
		return false
	}
	return (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && base[3] >= '1' && base[3] <= '9'
}
