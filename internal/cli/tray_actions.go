package cli

import (
	"os"
	"path/filepath"
	"strings"
	"sync"

	"sftpx/internal/proj"
	"sftpx/internal/tray"
)

// trayActions is what the tray menu does: the same Start and Stop as `sftpx start|stop` and the dashboard, the same
// dashboard server as `sftpx ui`, and the log window of `sftpx log -f`.
type trayActions struct {
	exe  string
	mu   sync.Mutex
	dash *dashboard
}

func projectName(path string) string {
	if entry, ok := registryEntry(path); ok {
		return entry.Name
	}
	return filepath.Base(path)
}

func (a *trayActions) Start(path string) tray.Result {
	name := projectName(path)
	ok, msg := uiBackend{exe: a.exe}.Start(path)
	return tray.Result{Path: path, Name: name, OK: ok, Message: strings.TrimPrefix(msg, "could not start "+name+": ")}
}

func (a *trayActions) Stop(path string) tray.Result {
	ok, msg := uiBackend{exe: a.exe}.Stop(path)
	return tray.Result{Path: path, Name: projectName(path), OK: ok, Message: msg}
}

// OpenDashboard starts the dashboard the first time and then reuses its address until the tray ends.
func (a *trayActions) OpenDashboard() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.dash == nil {
		d, err := startDashboard(a.exe)
		if err != nil {
			return err
		}
		a.dash = d
	}
	return openBrowser(a.dash.URL)
}

func (a *trayActions) OpenLog(path string) error {
	return openLogWindow(a.exe, path)
}

func (a *trayActions) HasLog(path string) bool {
	_, err := os.Stat(proj.LogPath(path))
	return err == nil
}
