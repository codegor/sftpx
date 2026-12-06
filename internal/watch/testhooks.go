package watch

import (
	"os"
	"strconv"
	"strings"
	"time"
)

// ignoreStopFile reads SFTPX_TEST_IGNORE_STOP=1: the watch ignores the stop file, so tests reach the kill path of stop.
func ignoreStopFile() bool {
	return os.Getenv("SFTPX_TEST_IGNORE_STOP") == "1"
}

// ProbeHook is the test setting of the health probe; zero values change nothing.
type ProbeHook struct {
	Drop    int
	Timeout time.Duration
	Every   time.Duration
}

// ProbeTestHook reads SFTPX_TEST_PROBE=drop:N,timeout:MS,every:MS (part 4, 8.7); unknown keys are ignored.
func ProbeTestHook() ProbeHook {
	var h ProbeHook
	for _, part := range strings.Split(os.Getenv("SFTPX_TEST_PROBE"), ",") {
		key, val, _ := strings.Cut(strings.TrimSpace(part), ":")
		n, err := strconv.Atoi(val)
		if err != nil || n < 0 {
			continue
		}
		switch key {
		case "drop":
			h.Drop = n
		case "timeout":
			h.Timeout = time.Duration(n) * time.Millisecond
		case "every":
			h.Every = time.Duration(n) * time.Millisecond
		}
	}
	return h
}
