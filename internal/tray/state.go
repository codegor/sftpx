package tray

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const logRotateBytes = 256 << 10

var logMu sync.Mutex

// dir is ~/.sftpx, the folder of the registry and of the tray files (HOME or USERPROFILE decides).
func dir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	d := filepath.Join(home, ".sftpx")
	if err := os.MkdirAll(d, 0o755); err != nil {
		return "", err
	}
	return d, nil
}

func pidFile(id string) string {
	if id == "" {
		return "tray.pid"
	}
	return "tray-" + id + ".pid"
}

func WritePid(id string, pid int) error {
	d, err := dir()
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(d, pidFile(id)), []byte(strconv.Itoa(pid)+"\n"), 0o644)
}

// ReadPid returns the pid of the running tray (from the pid file), false when there is none.
func ReadPid(id string) (int, bool) {
	d, err := dir()
	if err != nil {
		return 0, false
	}
	b, err := os.ReadFile(filepath.Join(d, pidFile(id)))
	if err != nil {
		return 0, false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	return pid, err == nil && pid > 0
}

func RemovePid(id string) {
	if d, err := dir(); err == nil {
		os.Remove(filepath.Join(d, pidFile(id)))
	}
}

// WriteErr writes the one line that tells the launcher why the tray could not start (control characters become ?).
func WriteErr(text string) error {
	d, err := dir()
	if err != nil {
		return err
	}
	line := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return '?'
		}
		return r
	}, text)
	return os.WriteFile(filepath.Join(d, "tray.err"), []byte(line+"\n"), 0o644)
}

func ReadErr() string {
	d, err := dir()
	if err != nil {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(d, "tray.err"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func RemoveErr() {
	if d, err := dir(); err == nil {
		os.Remove(filepath.Join(d, "tray.err"))
	}
}

// LogPath is ~/.sftpx/tray.log.
func LogPath() (string, error) {
	d, err := dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "tray.log"), nil
}

// Logf appends one time-stamped line to tray.log. A failure to write the log is not a reason to stop the tray.
func Logf(format string, args ...any) {
	logMu.Lock()
	defer logMu.Unlock()
	path, err := LogPath()
	if err != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s %s\n", time.Now().Format(time.RFC3339), strings.TrimRight(fmt.Sprintf(format, args...), "\n"))
}

// RotateLog moves tray.log to tray.log.1 when it is over 256 KiB, so the log never grows without a limit.
func RotateLog() error {
	logMu.Lock()
	defer logMu.Unlock()
	path, err := LogPath()
	if err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil || info.Size() <= logRotateBytes {
		return nil
	}
	return os.Rename(path, path+".1")
}
