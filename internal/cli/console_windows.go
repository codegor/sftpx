//go:build windows

package cli

import "syscall"

var getConsoleOutputCP = syscall.NewLazyDLL("kernel32.dll").NewProc("GetConsoleOutputCP")

// arrows gives the progress arrows: UTF-8 arrows only on a UTF-8 console (code page 65001).
func arrows() (up, down string) {
	cp, _, _ := getConsoleOutputCP.Call()
	if cp == 65001 {
		return "↑", "↓"
	}
	return "^", "v"
}
