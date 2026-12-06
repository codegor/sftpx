package watch

import (
	"context"
	"errors"
	"time"

	"sftpx/internal/scan"
	"sftpx/internal/xfer"
)

type Settings struct {
	Quiet, MaxWait, StableGap, Heartbeat time.Duration
	Retry                                []time.Duration
	StopGrace, Housekeeping              time.Duration
	DeleteMax                            int
	Create, Update, Delete               bool
	TolSec                               float64
	FileMode, DirMode                    string
	MaxCheck                             int
}

// FS is the local side: a full scan and a single lstat.
type FS interface {
	Scan() ([]scan.Entry, error)
	Stat(rel string) (scan.Entry, bool, error)
}

// Server is the remote side, one long-lived connection.
type Server interface {
	Check(ctx context.Context, paths []string) (xfer.CheckResult, error)
	Upload(ctx context.Context, p xfer.Plan, h xfer.Hooks) (xfer.Result, error)
	Redial(ctx context.Context) error
	Connected() bool
	Closed() <-chan error
	Describe() string
	User() string
	ServerPID() int
}

type Logger interface {
	Info(text string)
	Problem(text string)
	Detail(text string)
}

type Answer int

const (
	No Answer = iota
	Yes
)

var ErrNoDesktop = errors.New("no window can be shown")

type Asker interface {
	ConfirmDeletes(ctx context.Context, project, remote string, paths []string) (Answer, error)
}

type Notifier interface {
	Conflict(path string)
	Problem(path, kind, text string)
	DeletesHeld(n int, why string)
	Mode(text string)
	Stopped(text string)
}

type FailPolicy interface {
	OnSourceError(SourceError) (stop bool)
}

// StopPolicy is part 3's policy: an events failure stops the watch (no silent switch to poll).
type StopPolicy struct{}

func (StopPolicy) OnSourceError(SourceError) bool { return true }

type NoopNotifier struct{}

func (NoopNotifier) Conflict(string) {}

func (NoopNotifier) Problem(string, string, string) {}

func (NoopNotifier) DeletesHeld(int, string) {}

func (NoopNotifier) Mode(string) {}

func (NoopNotifier) Stopped(string) {}
