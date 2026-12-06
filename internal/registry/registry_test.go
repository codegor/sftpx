package registry

import "testing"

func TestAddTwiceKeepsOneEntry(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir := t.TempDir()
	for i := 0; i < 2; i++ {
		if err := Add("proj", dir); err != nil {
			t.Fatal(err)
		}
	}
	list, err := List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Name != "proj" {
		t.Fatalf("got %+v, want one entry", list)
	}
}

func TestListMissingFileIsEmpty(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	list, err := List()
	if err != nil || len(list) != 0 {
		t.Fatalf("got %+v, %v", list, err)
	}
}
