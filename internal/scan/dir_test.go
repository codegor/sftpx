package scan

import (
	"errors"
	"testing"
)

func rec(parts ...string) []byte {
	var b []byte
	for _, p := range parts {
		b = append(b, p...)
		b = append(b, 0)
	}
	return b
}

func TestParseDirEntriesSortedAndPathed(t *testing.T) {
	data := rec("USER\talex", "DIR\tw\talex",
		"-\tf\t4\t1700000000.5\troot\tb.txt",
		"w\td\t4096\t1700000001\talex\tzeta",
		"w\td\t4096\t1700000001\talex\tAlpha",
		"-\tf\t1\t1700000000\talex\ta\tb name",
		"END")
	l, err := ParseDir(data, "app")
	if err != nil {
		t.Fatal(err)
	}
	if l.User != "alex" || !l.DirWritable || l.DirOwner != "alex" || l.Truncated {
		t.Fatalf("header: %+v", l)
	}
	var paths []string
	for _, e := range l.Entries {
		paths = append(paths, e.Path)
	}
	want := []string{"app/Alpha", "app/zeta", "app/a\tb name", "app/b.txt"}
	if len(paths) != len(want) {
		t.Fatalf("paths %q, want %q", paths, want)
	}
	for i := range want {
		if paths[i] != want[i] {
			t.Errorf("entry %d: %q, want %q", i, paths[i], want[i])
		}
	}
}

func TestParseDirRefusals(t *testing.T) {
	cases := []struct{ record, kind string }{
		{"MISSING", "missing-root"},
		{"NODIR", "not-folder"},
		{"FILE", "is-file"},
		{"OUT", "outside"},
		{"LINK\tx", "link"},
		{"DENIED\troot", "denied"},
	}
	for _, c := range cases {
		_, err := ParseDir(rec(c.record), "x")
		var de *DirError
		if !errors.As(err, &de) || de.Kind != c.kind {
			t.Errorf("record %q: err %v, want kind %s", c.record, err, c.kind)
		}
	}
}

func TestParseDirCutAndBadLines(t *testing.T) {
	_, err := ParseDir(rec("USER\talex", "DIR\t-\talex"), "x")
	var de *DirError
	if !errors.As(err, &de) || de.Kind != "cut" {
		t.Errorf("no END: err %v, want cut", err)
	}
	for _, bad := range []string{"w\tf\tnot\t1\tu\tn", "w\tf\t1\tnope\tu\tn", "short"} {
		if _, err := ParseDir(rec("DIR\t-\tu", bad, "END"), "x"); err == nil {
			t.Errorf("bad line %q accepted", bad)
		}
	}
}

func TestParseDirTruncated(t *testing.T) {
	l, err := ParseDir(rec("DIR\t-\tu", "TRUNC\t2", "END"), ".")
	if err != nil || !l.Truncated {
		t.Errorf("truncated: %+v, %v", l, err)
	}
}
