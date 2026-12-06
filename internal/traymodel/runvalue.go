package traymodel

import "strings"

// RunValue is the data of the start-with-Windows entry: the program in quotes, then the tray command.
func RunValue(exe string) string {
	return `"` + strings.Trim(exe, `"`) + `" tray`
}
