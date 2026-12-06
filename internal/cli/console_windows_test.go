//go:build windows

package cli

import "testing"

func TestArrows(t *testing.T) {
	cp, _, _ := getConsoleOutputCP.Call()
	up, down := arrows()
	if cp == 65001 {
		if up != "↑" || down != "↓" {
			t.Errorf("UTF-8 console gave %q %q", up, down)
		}
		return
	}
	if up != "^" || down != "v" {
		t.Errorf("code page %d gave %q %q, want ASCII", cp, up, down)
	}
}
