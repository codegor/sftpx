package xfer

import (
	"errors"
	"reflect"
	"testing"

	"sftpx/internal/scan"
	"sftpx/internal/state"
)

func paths(items []Item) []string {
	var out []string
	for _, it := range items {
		out = append(out, it.Path)
	}
	return out
}

func TestBuildPlanCompareRows(t *testing.T) {
	local := []scan.Entry{
		{Path: "new.txt", Type: 'f', Size: 3, Mtime: 100},
		{Path: "newer.txt", Type: 'f', Size: 3, Mtime: 200},
		{Path: "older.txt", Type: 'f', Size: 3, Mtime: 100},
		{Path: "same.txt", Type: 'f', Size: 3, Mtime: 100},
	}
	remote := scan.Listing{State: "nonempty", RootWritable: true, Entries: []scan.Entry{
		{Path: "newer.txt", Type: 'f', Size: 3, Mtime: 100, Writable: true},
		{Path: "older.txt", Type: 'f', Size: 3, Mtime: 200, Writable: true},
		{Path: "same.txt", Type: 'f', Size: 3, Mtime: 100, Writable: true},
		{Path: "gone.txt", Type: 'f', Size: 1, Mtime: 100, Writable: true},
	}}
	p, err := BuildPlan(local, remote, state.NewManifest(), nil, Options{Dir: Up, TolSec: 2})
	if err != nil {
		t.Fatal(err)
	}
	if p.Mode != "compare" {
		t.Errorf("mode %s", p.Mode)
	}
	if got := paths(p.Send); !reflect.DeepEqual(got, []string{"new.txt", "newer.txt"}) {
		t.Errorf("send %v", got)
	}
	if got := paths(p.Skip); !reflect.DeepEqual(got, []string{"older.txt"}) {
		t.Errorf("skip %v", got)
	}
	if p.Same != 1 || p.OtherSide != 1 || len(p.Delete) != 0 {
		t.Errorf("same %d, other side %d, delete %v", p.Same, p.OtherSide, p.Delete)
	}
}

func TestBuildPlanStreamIntoEmptyTarget(t *testing.T) {
	local := []scan.Entry{{Path: "a.txt", Type: 'f', Size: 3, Mtime: 100}}
	p, err := BuildPlan(local, scan.Listing{State: "empty", RootWritable: true}, state.NewManifest(), nil, Options{Dir: Up})
	if err != nil {
		t.Fatal(err)
	}
	if p.Mode != "stream" || len(p.Send) != 1 || p.Send[0].Reason != "new" {
		t.Errorf("plan %+v", p)
	}
}

func TestBuildPlanEmptySourceGuard(t *testing.T) {
	remote := scan.Listing{State: "nonempty", RootWritable: true, Entries: []scan.Entry{
		{Path: "a", Type: 'f', Writable: true}, {Path: "b", Type: 'f', Writable: true},
		{Path: "c", Type: 'f', Writable: true}, {Path: "d", Type: 'f', Writable: true},
	}}
	_, err := BuildPlan(nil, remote, state.NewManifest(), nil, Options{Dir: Up, Delete: true})
	var ese *EmptySourceError
	if !errors.Is(err, ErrEmptySource) || !errors.As(err, &ese) || ese.Count != 4 {
		t.Fatalf("guard: %v", err)
	}
	p, err := BuildPlan(nil, remote, state.NewManifest(), nil, Options{Dir: Up, Delete: true, Force: true})
	if err != nil || len(p.Delete) != 4 {
		t.Errorf("forced delete: %d items, %v", len(p.Delete), err)
	}
}

func TestBuildPlanNotWritableWarning(t *testing.T) {
	local := []scan.Entry{{Path: "config/app.php", Type: 'f', Size: 3, Mtime: 300}}
	remote := scan.Listing{User: "alex", State: "nonempty", RootWritable: true, Entries: []scan.Entry{
		{Path: "config", Type: 'd', Owner: "root", Writable: false},
		{Path: "config/app.php", Type: 'f', Size: 3, Mtime: 100, Owner: "root", Writable: false},
	}}
	p, err := BuildPlan(local, remote, state.NewManifest(), nil, Options{Dir: Up, TolSec: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Send) != 0 || len(p.Warn) != 1 || p.Warn[0].Kind != "not writable" {
		t.Errorf("send %v warn %v", p.Send, p.Warn)
	}
}

func TestBuildPlanWindowsCaseClash(t *testing.T) {
	remote := scan.Listing{State: "nonempty", RootWritable: true, Entries: []scan.Entry{
		{Path: "A.txt", Type: 'f', Size: 1, Mtime: 100},
		{Path: "a:b.txt", Type: 'f', Size: 1, Mtime: 100},
	}}
	local := []scan.Entry{{Path: "a.txt", Type: 'f', Size: 9, Mtime: 1}}
	p, err := BuildPlan(local, remote, state.NewManifest(), nil, Options{Dir: Down, TolSec: 2, GOOS: "windows"})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Send) != 0 || len(p.Warn) != 2 {
		t.Errorf("send %v warn %v", p.Send, p.Warn)
	}
	p, err = BuildPlan(local, remote, state.NewManifest(), nil, Options{Dir: Down, TolSec: 2, GOOS: "linux"})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Warn) != 0 {
		t.Errorf("linux client warned: %v", p.Warn)
	}
}

func TestBuildPlanWarnsWhenRemoteFolderOnPathIsALink(t *testing.T) {
	local := []scan.Entry{
		{Path: "app/x.txt", Type: 'f', Size: 3, Mtime: 100},
		{Path: "ok.txt", Type: 'f', Size: 3, Mtime: 100},
	}
	remote := scan.Listing{State: "nonempty", RootWritable: true, Entries: []scan.Entry{
		{Path: "app", Type: 'l', Writable: true},
	}}
	p, err := BuildPlan(local, remote, state.NewManifest(), nil, Options{Dir: Up, TolSec: 2})
	if err != nil {
		t.Fatal(err)
	}
	if got := paths(p.Send); !reflect.DeepEqual(got, []string{"ok.txt"}) {
		t.Errorf("send %v", got)
	}
	if len(p.Warn) != 1 || p.Warn[0].Path != "app/x.txt" || p.Warn[0].Kind != "link in path" {
		t.Errorf("warn %#v", p.Warn)
	}
}
