package scan

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"sftpx/internal/ignore"
)

func TestParseRemoteOddNames(t *testing.T) {
	data := "USER\talex\x00" +
		"w\tf\t3\t1764612000.5\talex\tplain.txt\x00" +
		"-\tf\t4\t1764612001.0\troot\tx y\ttab.txt\x00" +
		"w\tf\t2\t1.0\talex\tit's \"q\".txt\x00" +
		"w\tf\t2\t1.0\talex\tcafé.txt\x00" +
		"w\tf\t2\t1.0\talex\tline\nbreak.txt\x00" +
		"w\td\t0\t1.0\talex\tnode_modules\x00" +
		"w\tf\t9\t1.0\talex\tnode_modules/a.js\x00"
	l, err := ParseRemote([]byte(data), ignore.New([]string{"node_modules/"}))
	if err != nil {
		t.Fatal(err)
	}
	if l.User != "alex" || l.Missing {
		t.Fatalf("user %q missing %v", l.User, l.Missing)
	}
	var paths []string
	for _, e := range l.Entries {
		paths = append(paths, e.Path)
	}
	want := []string{"café.txt", "it's \"q\".txt", "line\nbreak.txt", "plain.txt", "x y\ttab.txt"}
	if !reflect.DeepEqual(paths, want) {
		t.Fatalf("paths = %q, want %q", paths, want)
	}
	for _, e := range l.Entries {
		if e.Path == "x y\ttab.txt" && (e.Writable || e.Owner != "root") {
			t.Errorf("tab entry: writable %v owner %q", e.Writable, e.Owner)
		}
		if e.Path == "plain.txt" && (!e.Writable || e.Size != 3 || e.Mtime != 1764612000.5) {
			t.Errorf("plain entry: %+v", e)
		}
	}
}

func TestParseRemoteMissing(t *testing.T) {
	l, err := ParseRemote([]byte("MISSING\x00"), ignore.New(nil))
	if err != nil {
		t.Fatal(err)
	}
	if !l.Missing || len(l.Entries) != 0 {
		t.Fatalf("got %+v", l)
	}
}

func TestParseRemoteRejectsGarbage(t *testing.T) {
	if _, err := ParseRemote([]byte("nonsense\x00"), ignore.New(nil)); err == nil {
		t.Fatal("expected an error")
	}
}

func TestLocalWalk(t *testing.T) {
	root := t.TempDir()
	files := [][2]string{
		{"a.txt", "1"},
		{"sub/b.txt", "22"},
		{"node_modules/x.js", "3"},
		{"debug.log", "4"},
		{".sftpx/config.json", "{}"},
	}
	for _, f := range files {
		p, c := f[0], f[1]
		full := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := Local(root, ignore.New([]string{"node_modules/", "*.log"}))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.Path+":"+string(e.Type))
	}
	want := []string{"a.txt:f", "sub:d", "sub/b.txt:f"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestLocalProgressCountsEveryEntry(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"a.txt", "d/b.txt", "d/c.txt", "skip/x.txt"} {
		p := filepath.Join(root, filepath.FromSlash(name))
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var seen []int
	entries, err := LocalProgress(root, ignore.New([]string{"skip/"}), func(n int) { seen = append(seen, n) })
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 4 || !reflect.DeepEqual(seen, []int{1, 2, 3, 4}) {
		t.Fatalf("%d entries, progress %v", len(entries), seen)
	}
}
