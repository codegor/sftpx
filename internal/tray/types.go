// Package tray is the Windows notification-area icon of part 6. The window, the icon and the menu are Win32 calls
// (tray_windows.go); everything they show comes from traymodel, and everything they do goes through Actions.
package tray

import (
	"errors"
	"time"

	"sftpx/internal/proj"
	"sftpx/internal/traymodel"
)

var (
	ErrAlreadyRunning = errors.New("tray already running")
	ErrUnsupported    = errors.New("the tray icon is Windows-only")
)

// Source gives the project states; the cli reads the registry and inspects each project, as `sftpx ps` does.
type Source interface {
	Snapshot(now time.Time) []proj.Info
}

type Result = traymodel.Result

// Actions starts, stops and opens things. Start and Stop block (up to 30 s); they are never called on the UI thread.
type Actions interface {
	Start(path string) Result
	Stop(path string) Result
	OpenDashboard() error
	OpenLog(path string) error
	HasLog(path string) bool
}

type Config struct {
	Source    Source
	Actions   Actions
	Ago       func(now time.Time, rfc3339 string) string
	Restart   bool
	Interval  time.Duration
	ID        string
	DumpPath  string
	AssumeYes bool
	Logf      func(format string, args ...any)
}
