package cli

import (
	"os"
	"strconv"
	"time"
)

// trayHooks are the test variables of part 6, section 11. They are read only here.
type trayHooks struct {
	NoDetach  bool
	Child     bool
	ID        string
	Dump      string
	Interval  time.Duration
	RunKey    string
	AssumeYes bool
}

func trayHook() trayHooks {
	h := trayHooks{
		NoDetach:  os.Getenv("SFTPX_TRAY_NO_DETACH") == "1",
		Child:     os.Getenv("SFTPX_TRAY_CHILD") == "1",
		ID:        os.Getenv("SFTPX_TRAY_ID"),
		Dump:      os.Getenv("SFTPX_TRAY_DUMP"),
		Interval:  2 * time.Second,
		RunKey:    trayRunKey,
		AssumeYes: os.Getenv("SFTPX_TRAY_ASSUME_YES") == "1",
	}
	if ms, err := strconv.Atoi(os.Getenv("SFTPX_TRAY_INTERVAL_MS")); err == nil && ms > 0 {
		h.Interval = time.Duration(ms) * time.Millisecond
	}
	if key := os.Getenv("SFTPX_TRAY_RUNKEY"); key != "" {
		h.RunKey = key
	}
	return h
}
