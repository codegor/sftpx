package compare

import (
	"testing"

	"sftpx/internal/scan"
)

func TestCompareStatuses(t *testing.T) {
	local := []scan.Entry{
		{Path: "same.txt", Type: 'f', Size: 3, Mtime: 1000},
		{Path: "edge.txt", Type: 'f', Size: 3, Mtime: 1002},
		{Path: "newer.txt", Type: 'f', Size: 3, Mtime: 1002.5},
		{Path: "older.txt", Type: 'f', Size: 3, Mtime: 1000},
		{Path: "size.txt", Type: 'f', Size: 5, Mtime: 1000},
		{Path: "lonely.txt", Type: 'f', Size: 1, Mtime: 1000},
		{Path: "link", Type: 'l', Size: 1, Mtime: 1000},
		{Path: "dir", Type: 'd'},
	}
	remote := []scan.Entry{
		{Path: "same.txt", Type: 'f', Size: 3, Mtime: 1000},
		{Path: "edge.txt", Type: 'f', Size: 3, Mtime: 1000},
		{Path: "newer.txt", Type: 'f', Size: 3, Mtime: 1000},
		{Path: "older.txt", Type: 'f', Size: 3, Mtime: 1002.5},
		{Path: "size.txt", Type: 'f', Size: 3, Mtime: 1000},
		{Path: "remoteonly.txt", Type: 'f', Size: 1, Mtime: 1000},
		{Path: "link", Type: 'f', Size: 1, Mtime: 1000},
		{Path: "dir", Type: 'd'},
	}
	want := []struct {
		path, status string
	}{
		{"edge.txt", Same},
		{"link", Skipped},
		{"lonely.txt", OnlyLocal},
		{"newer.txt", LocalNewer},
		{"older.txt", RemoteNewer},
		{"remoteonly.txt", OnlyRemote},
		{"same.txt", Same},
		{"size.txt", SizeDiffers},
	}
	rows := Compare(local, remote, 2)
	if len(rows) != len(want) {
		t.Fatalf("got %d rows, want %d: %+v", len(rows), len(want), rows)
	}
	for i, w := range want {
		if rows[i].Path != w.path || rows[i].Status != w.status {
			t.Errorf("row %d = %s %q, want %s %q", i, rows[i].Path, rows[i].Status, w.path, w.status)
		}
	}
}

func TestCompareEmpty(t *testing.T) {
	if rows := Compare(nil, nil, 2); len(rows) != 0 {
		t.Fatalf("got %d rows", len(rows))
	}
}
