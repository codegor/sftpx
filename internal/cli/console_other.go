//go:build !windows

package cli

// arrows gives the progress arrows for the terminal.
func arrows() (up, down string) {
	return "↑", "↓"
}
