package ignore

import "testing"

func TestSftpxPartIsIgnoredAtAnyDepth(t *testing.T) {
	m := New(nil)
	for _, p := range []string{".x.txt.sftpx-part", "a/b/.c.sftpx-part"} {
		if !m.Match(p, false) {
			t.Errorf("%s is not ignored", p)
		}
	}
	if m.Match("x.sftpx-part", false) {
		t.Error("x.sftpx-part (no leading dot) is ignored")
	}
}
