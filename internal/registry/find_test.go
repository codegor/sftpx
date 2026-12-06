package registry

import (
	"path/filepath"
	"testing"
)

func useHome(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
}

func TestAddRenamesAndRemove(t *testing.T) {
	useHome(t)
	dir := t.TempDir()
	if err := Add("shop", dir); err != nil {
		t.Fatal(err)
	}
	if err := Add("store", dir); err != nil {
		t.Fatal(err)
	}
	list, _ := List()
	if len(list) != 1 || list[0].Name != "store" {
		t.Fatalf("rename: %+v", list)
	}
	if err := Remove(dir); err != nil {
		t.Fatal(err)
	}
	if list, _ := List(); len(list) != 0 {
		t.Fatalf("remove: %+v", list)
	}
	if err := Remove(filepath.Join(dir, "other")); err != nil {
		t.Fatalf("removing an unlisted folder must not fail: %v", err)
	}
}

func TestFindExactBeforeFold(t *testing.T) {
	useHome(t)
	if err := Add("Shop", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if err := Add("shop", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	got, err := Find("shop")
	if err != nil || len(got) != 1 || got[0].Name != "shop" {
		t.Fatalf("exact match first: %+v %v", got, err)
	}
	got, _ = Find("SHOP")
	if len(got) != 2 {
		t.Fatalf("case-insensitive matches: %+v", got)
	}
	if got, _ := Find("none"); len(got) != 0 {
		t.Fatalf("unknown name: %+v", got)
	}
}
