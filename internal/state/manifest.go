package state

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const manifestHeader = "# sftpx manifest 1"

// Rec is the server's state of a file at the last sync (size, unix mtime).
type Rec struct {
	Size  int64
	Mtime float64
}

type Manifest struct {
	recs map[string]Rec
}

func manifestPath(root string) string {
	return filepath.Join(root, ".sftpx", "manifest")
}

func NewManifest() *Manifest {
	return &Manifest{recs: map[string]Rec{}}
}

// LoadManifest reads .sftpx/manifest. A missing file is an empty manifest; a bad line is skipped.
func LoadManifest(root string) (*Manifest, error) {
	m := NewManifest()
	f, err := os.Open(manifestPath(root))
	if os.IsNotExist(err) {
		return m, nil
	}
	if err != nil {
		return m, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	for sc.Scan() {
		line := sc.Text()
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) != 3 {
			continue
		}
		size, err1 := strconv.ParseInt(parts[0], 10, 64)
		mtime, err2 := strconv.ParseFloat(parts[1], 64)
		if err1 != nil || err2 != nil || parts[2] == "" {
			continue
		}
		m.recs[parts[2]] = Rec{Size: size, Mtime: mtime}
	}
	return m, sc.Err()
}

func (m *Manifest) Get(path string) (Rec, bool) {
	r, ok := m.recs[path]
	return r, ok
}

// Set ignores a path with a newline: such a path cannot be written as one manifest line.
func (m *Manifest) Set(path string, r Rec) {
	if strings.ContainsAny(path, "\n\r") {
		return
	}
	m.recs[path] = r
}

func (m *Manifest) Delete(path string) {
	delete(m.recs, path)
}

// Save writes the manifest through a temp file and a rename, so a broken write leaves the old file.
func (m *Manifest) Save(root string) error {
	dir := filepath.Join(root, ".sftpx")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	paths := make([]string, 0, len(m.recs))
	for p := range m.recs {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	var b bytes.Buffer
	b.WriteString(manifestHeader + "\n")
	for _, p := range paths {
		r := m.recs[p]
		fmt.Fprintf(&b, "%d\t%s\t%s\n", r.Size, strconv.FormatFloat(r.Mtime, 'f', -1, 64), p)
	}
	tmp, err := os.CreateTemp(dir, "manifest-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, werr := tmp.Write(b.Bytes())
	cerr := tmp.Close()
	if werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(name, manifestPath(root))
	}
	if werr != nil {
		os.Remove(name)
	}
	return werr
}
