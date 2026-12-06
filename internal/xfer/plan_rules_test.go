package xfer

import (
	"reflect"
	"testing"

	"sftpx/internal/scan"
	"sftpx/internal/state"
)

func TestBuildPlanConflictByManifestUp(t *testing.T) {
	local := []scan.Entry{{Path: "f.txt", Type: 'f', Size: 3, Mtime: 300}}
	remote := scan.Listing{State: "nonempty", RootWritable: true, Entries: []scan.Entry{
		{Path: "f.txt", Type: 'f', Size: 3, Mtime: 100, Writable: true}}}
	cases := []struct {
		name string
		rec  *state.Rec
		send bool
	}{
		{"no record is never a conflict", nil, true},
		{"server unchanged since the last sync", &state.Rec{Size: 3, Mtime: 100}, true},
		{"server size changed", &state.Rec{Size: 5, Mtime: 100}, false},
		{"server mtime moved", &state.Rec{Size: 3, Mtime: 150}, false},
		{"server mtime moved within the tolerance", &state.Rec{Size: 3, Mtime: 101}, true},
	}
	for _, c := range cases {
		man := state.NewManifest()
		if c.rec != nil {
			man.Set("f.txt", *c.rec)
		}
		p, err := BuildPlan(local, remote, man, nil, Options{Dir: Up, TolSec: 2})
		if err != nil {
			t.Fatal(err)
		}
		if c.send {
			if len(p.Send) != 1 || p.Send[0].Reason != "local newer" || len(p.Skip) != 0 {
				t.Errorf("%s: send %+v skip %+v", c.name, p.Send, p.Skip)
			}
		} else if len(p.Send) != 0 || len(p.Skip) != 1 || p.Skip[0].Reason != "conflict" {
			t.Errorf("%s: send %+v skip %+v", c.name, p.Send, p.Skip)
		}
	}
}

func TestBuildPlanConflictByManifestDown(t *testing.T) {
	local := []scan.Entry{{Path: "f.txt", Type: 'f', Size: 3, Mtime: 150}}
	remote := scan.Listing{State: "nonempty", RootWritable: true, Entries: []scan.Entry{
		{Path: "f.txt", Type: 'f', Size: 3, Mtime: 300, Writable: true}}}
	cases := []struct {
		name string
		rec  *state.Rec
		send bool
	}{
		{"no record is never a conflict", nil, true},
		{"local file unchanged since the last sync", &state.Rec{Size: 3, Mtime: 150}, true},
		{"local mtime moved", &state.Rec{Size: 3, Mtime: 100}, false},
		{"local size differs from the record", &state.Rec{Size: 4, Mtime: 150}, false},
	}
	for _, c := range cases {
		man := state.NewManifest()
		if c.rec != nil {
			man.Set("f.txt", *c.rec)
		}
		p, err := BuildPlan(local, remote, man, nil, Options{Dir: Down, TolSec: 2})
		if err != nil {
			t.Fatal(err)
		}
		if c.send {
			if len(p.Send) != 1 || p.Send[0].Reason != "remote newer" || len(p.Skip) != 0 {
				t.Errorf("%s: send %+v skip %+v", c.name, p.Send, p.Skip)
			}
		} else if len(p.Send) != 0 || len(p.Skip) != 1 || p.Skip[0].Reason != "conflict" {
			t.Errorf("%s: send %+v skip %+v", c.name, p.Send, p.Skip)
		}
	}
}

func TestBuildPlanOpenConflictAndForce(t *testing.T) {
	local := []scan.Entry{{Path: "f.txt", Type: 'f', Size: 3, Mtime: 300}}
	remote := scan.Listing{State: "nonempty", RootWritable: true, Entries: []scan.Entry{
		{Path: "f.txt", Type: 'f', Size: 3, Mtime: 100, Writable: true}}}

	p, err := BuildPlan(local, remote, state.NewManifest(), []string{"f.txt"}, Options{Dir: Up, TolSec: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Send) != 0 || len(p.Skip) != 1 || p.Skip[0].Reason != "conflict" {
		t.Errorf("open conflict: send %+v skip %+v", p.Send, p.Skip)
	}

	p, err = BuildPlan(local, remote, state.NewManifest(), []string{"f.txt"}, Options{Dir: Up, TolSec: 2, Force: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Send) != 1 || p.Send[0].Reason != "local newer, overwrites a conflict" || len(p.Skip) != 0 {
		t.Errorf("forced: send %+v skip %+v", p.Send, p.Skip)
	}

	man := state.NewManifest()
	man.Set("f.txt", state.Rec{Size: 5, Mtime: 100})
	p, err = BuildPlan(local, remote, man, nil, Options{Dir: Up, TolSec: 2, Force: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Send) != 1 || p.Send[0].Reason != "local newer, overwrites a conflict" {
		t.Errorf("forced manifest conflict: send %+v", p.Send)
	}
}

func TestBuildPlanFolderOrderForDirsAndRmDirs(t *testing.T) {
	local := []scan.Entry{
		{Path: "a", Type: 'd'}, {Path: "a/b", Type: 'd'}, {Path: "a/b/c", Type: 'd'},
		{Path: "a/b/c/d.txt", Type: 'f', Size: 1, Mtime: 100},
		{Path: "empty", Type: 'd'},
		{Path: "z.txt", Type: 'f', Size: 1, Mtime: 100},
	}
	p, err := BuildPlan(local, scan.Listing{State: "empty", RootWritable: true}, state.NewManifest(), nil, Options{Dir: Up})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"a", "empty", "a/b", "a/b/c"}; !reflect.DeepEqual(p.Dirs, want) {
		t.Errorf("dirs %v, want %v", p.Dirs, want)
	}

	remote := scan.Listing{State: "nonempty", RootWritable: true, Entries: []scan.Entry{
		{Path: "old", Type: 'd', Writable: true},
		{Path: "old/deep", Type: 'd', Writable: true},
		{Path: "old/deep/f.txt", Type: 'f', Size: 1, Mtime: 100, Writable: true},
		{Path: "keep.txt", Type: 'f', Size: 1, Mtime: 100, Writable: true},
	}}
	keep := []scan.Entry{{Path: "keep.txt", Type: 'f', Size: 1, Mtime: 100}}
	p, err = BuildPlan(keep, remote, state.NewManifest(), nil, Options{Dir: Up, TolSec: 2, Delete: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := paths(p.Delete); !reflect.DeepEqual(got, []string{"old/deep/f.txt"}) {
		t.Errorf("delete %v", got)
	}
	if want := []string{"old/deep", "old"}; !reflect.DeepEqual(p.RmDirs, want) {
		t.Errorf("rmdirs %v, want %v (deepest first)", p.RmDirs, want)
	}
}

func TestBuildPlanWindowsInvalidNames(t *testing.T) {
	remote := scan.Listing{State: "nonempty", Entries: []scan.Entry{
		{Path: "a:b.txt", Type: 'f', Size: 1, Mtime: 100},
		{Path: "CON", Type: 'f', Size: 1, Mtime: 100},
		{Path: "x.", Type: 'f', Size: 1, Mtime: 100},
		{Path: "ok.txt", Type: 'f', Size: 1, Mtime: 100},
	}}
	p, err := BuildPlan(nil, remote, state.NewManifest(), nil, Options{Dir: Down, TolSec: 2, GOOS: "windows"})
	if err != nil {
		t.Fatal(err)
	}
	if got := paths(p.Send); !reflect.DeepEqual(got, []string{"ok.txt"}) {
		t.Errorf("send %v", got)
	}
	if len(p.Warn) != 3 {
		t.Fatalf("warn %+v", p.Warn)
	}
	for _, w := range p.Warn {
		if w.Kind != "invalid name" {
			t.Errorf("%s: kind %q", w.Path, w.Kind)
		}
	}
}

func TestBuildPlanWindowsFolderCaseDifferentFilesDoNotClash(t *testing.T) {
	remote := scan.Listing{State: "nonempty", Entries: []scan.Entry{
		{Path: "Dir/x", Type: 'f', Size: 1, Mtime: 100},
		{Path: "dir/y", Type: 'f', Size: 1, Mtime: 100},
	}}
	p, err := BuildPlan(nil, remote, state.NewManifest(), nil, Options{Dir: Down, TolSec: 2, GOOS: "windows"})
	if err != nil {
		t.Fatal(err)
	}
	if got := paths(p.Send); !reflect.DeepEqual(got, []string{"Dir/x", "dir/y"}) || len(p.Warn) != 0 {
		t.Errorf("send %v warn %+v", got, p.Warn)
	}
}

func TestBuildPlanWindowsDeleteKeepsClashingLocalFile(t *testing.T) {
	local := []scan.Entry{{Path: "a.txt", Type: 'f', Size: 14, Mtime: 100}}
	remote := scan.Listing{State: "nonempty", Entries: []scan.Entry{
		{Path: "A.txt", Type: 'f', Size: 1, Mtime: 100},
		{Path: "zz.txt", Type: 'f', Size: 2, Mtime: 100},
	}}
	p, err := BuildPlan(local, remote, state.NewManifest(), nil, Options{Dir: Down, TolSec: 2, Delete: true, GOOS: "windows"})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Delete) != 0 {
		t.Errorf("the clashing local file is in delete: %+v", p.Delete)
	}
	if got := paths(p.Send); !reflect.DeepEqual(got, []string{"zz.txt"}) {
		t.Errorf("send %v", got)
	}
	if len(p.Warn) != 1 || p.Warn[0].Kind != "case clash" ||
		p.Warn[0].Text != "case clash: A.txt and a.txt (Windows treats them as one file)" {
		t.Errorf("warn %+v", p.Warn)
	}

	p, err = BuildPlan(local, remote, state.NewManifest(), nil, Options{Dir: Down, TolSec: 2, Delete: true, GOOS: "linux"})
	if err != nil {
		t.Fatal(err)
	}
	if got := paths(p.Delete); !reflect.DeepEqual(got, []string{"a.txt"}) || len(p.Warn) != 0 {
		t.Errorf("linux client: delete %v warn %+v", got, p.Warn)
	}
}

func TestBuildPlanWindowsFolderCaseClashKeepsLocalFile(t *testing.T) {
	local := []scan.Entry{{Path: "dir/x", Type: 'f', Size: 9, Mtime: 1}}
	remote := scan.Listing{State: "nonempty", Entries: []scan.Entry{
		{Path: "Dir/x", Type: 'f', Size: 1, Mtime: 100},
	}}
	p, err := BuildPlan(local, remote, state.NewManifest(), nil, Options{Dir: Down, TolSec: 2, Delete: true, GOOS: "windows"})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Delete) != 0 || len(p.Send) != 0 {
		t.Errorf("delete %+v send %+v", p.Delete, p.Send)
	}
	if len(p.Warn) != 1 || p.Warn[0].Text != "case clash: Dir/x and dir/x (Windows treats them as one file)" {
		t.Errorf("warn %+v", p.Warn)
	}
}
