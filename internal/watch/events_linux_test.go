//go:build linux

package watch

import (
	"encoding/binary"
	"testing"
)

func inotifyRecord(wd int32, mask uint32, name string) []byte {
	n := len(name) + 1
	pad := (8 - n%8) % 8
	buf := make([]byte, 16+n+pad)
	binary.LittleEndian.PutUint32(buf[0:], uint32(wd))
	binary.LittleEndian.PutUint32(buf[4:], mask)
	binary.LittleEndian.PutUint32(buf[12:], uint32(n+pad))
	copy(buf[16:], name)
	return buf
}

func TestParseInotifyRecords(t *testing.T) {
	var buf []byte
	buf = append(buf, inotifyRecord(1, 0x100, "new.txt")...)
	buf = append(buf, inotifyRecord(1, 0x200, "gone")...)
	buf = append(buf, inotifyRecord(2, 0x4000, "ü-日本.txt")...)
	got := parseInotify(buf)
	if len(got) != 3 {
		t.Fatalf("records = %d", len(got))
	}
	if got[0].Name != "new.txt" || got[0].Mask != 0x100 || got[1].Name != "gone" || got[2].Name != "ü-日本.txt" || got[2].Wd != 2 {
		t.Fatalf("records = %+v", got)
	}
}
