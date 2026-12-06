//go:build darwin

package tray

import (
	"os"
	"runtime"
)

// AppKit must run on the process main thread. The tray command is locked to it here, before main runs.
func init() {
	if len(os.Args) > 1 && os.Args[1] == "tray" {
		runtime.LockOSThread()
	}
}

func onMainThread() bool {
	return mainNP() == 1
}
