package cli

import "sftpx/internal/transport"

// terminalLogArgs are the osascript arguments that open a Terminal window running `sftpx log -f` in the project folder.
// The command line is the last argument (argv item 1), so a quote or a space in a folder name cannot break the script.
func terminalLogArgs(exe, dir string) []string {
	return []string{
		"-e", "on run argv",
		"-e", `tell application "Terminal"`,
		"-e", "activate",
		"-e", "do script (item 1 of argv)",
		"-e", "end tell",
		"-e", "end run",
		"cd " + transport.ShellQuote(dir) + " && " + transport.ShellQuote(exe) + " log -f",
	}
}
