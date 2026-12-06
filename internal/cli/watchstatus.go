package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"sftpx/internal/state"
)

const (
	statusSilentAfter = 30 * time.Second
	statusRetryRead   = 100 * time.Millisecond
)

// watchInfo is the watch state as status shows it in JSON (state.WatchState without seq and updated).
type watchInfo struct {
	PID            int                  `json:"pid"`
	Started        string               `json:"started"`
	Mode           string               `json:"mode"`
	ModeReason     string               `json:"modeReason"`
	ModeSince      string               `json:"modeSince"`
	Connection     string               `json:"connection"`
	ConnectionNote string               `json:"connectionNote"`
	ServerPID      int                  `json:"serverPid"`
	Batches        int                  `json:"batches"`
	SentFiles      int                  `json:"sentFiles"`
	LastBatch      string               `json:"lastBatch"`
	LastSync       string               `json:"lastSync"`
	LastSyncFiles  int                  `json:"lastSyncFiles"`
	Pending        int                  `json:"pending"`
	HeldDeletes    int                  `json:"heldDeletes"`
	Idle           bool                 `json:"idle"`
	Conflicts      int                  `json:"conflicts"`
	Problems       []state.WatchProblem `json:"problems"`
	SilentSeconds  int                  `json:"silentSeconds"`
	LastProbe      string               `json:"lastProbe"`
	ProbeNote      string               `json:"probeNote"`
	BaseSame       int                  `json:"baseSame"`
	BaseOld        int                  `json:"baseOld"`
	RemoteMissing  bool                 `json:"remoteMissing"`
}

type watchView struct {
	State string
	Note  string
	Info  *watchInfo
	Lines []string
	ws    state.WatchState
}

// watchStatus reads the lock and the state file; it never connects.
func watchStatus(root string, now time.Time) watchView {
	if _, err := os.Stat(filepath.Join(root, ".sftpx", "lock")); err != nil {
		return watchView{State: "stopped", Note: "(start it with: sftpx start)"}
	}
	pid, ok := state.ReadLock(root)
	if !ok {
		return watchView{State: "stopped", Note: "(start it with: sftpx start)"}
	}
	if !state.PidAlive(pid) {
		return watchView{State: "stopped", Note: fmt.Sprintf("(the last watch, pid %d, ended without cleaning up)", pid)}
	}
	ws, err := state.ReadWatchState(root)
	if err != nil {
		time.Sleep(statusRetryRead)
		ws, err = state.ReadWatchState(root)
	}
	if err != nil {
		return watchView{State: "running", Note: fmt.Sprintf("(pid %d)", pid)}
	}
	v := watchView{State: "running"}
	silent := 0
	if t, err := time.Parse(time.RFC3339, ws.Updated); err == nil && now.Sub(t) > statusSilentAfter {
		silent = int(now.Sub(t) / time.Second)
		v.Note = fmt.Sprintf("(pid %d) but silent for %d s", pid, silent)
	} else {
		since := ""
		if t, err := time.Parse(time.RFC3339, ws.Started); err == nil {
			since = ", since " + t.Format("15:04")
		}
		v.Note = fmt.Sprintf("(pid %d%s, mode %s, %s)", pid, since, ws.Mode, ws.Connection)
	}
	info := watchInfo{PID: ws.PID, Started: ws.Started, Mode: ws.Mode, ModeReason: ws.ModeReason, ModeSince: ws.ModeSince,
		Connection: ws.Connection, ConnectionNote: ws.ConnectionNote, ServerPID: ws.ServerPID, Batches: ws.Batches,
		SentFiles: ws.SentFiles, LastBatch: ws.LastBatch, LastSync: ws.LastSync, LastSyncFiles: ws.LastSyncFiles,
		Pending: ws.Pending, HeldDeletes: ws.HeldDeletes, Idle: ws.Idle, Conflicts: ws.Conflicts,
		Problems: ws.Problems, SilentSeconds: silent, LastProbe: ws.LastProbe, ProbeNote: ws.ProbeNote,
		BaseSame: ws.BaseSame, BaseOld: ws.BaseOld, RemoteMissing: ws.RemoteMissing}
	v.Info = &info
	v.ws = ws
	v.Lines = watchLines(ws, now)
	return v
}

func watchLines(ws state.WatchState, now time.Time) []string {
	var lines []string
	sync := "never"
	if t, err := time.Parse(time.RFC3339, ws.LastSync); err == nil {
		sync = fmt.Sprintf("%s: %s", agoText(now, t), syncFilesText(ws.LastSyncFiles))
	}
	lines = append(lines, "sync       "+sync)
	pending := "none"
	if ws.Pending > 0 {
		pending = fmt.Sprintf("%d change(s)", ws.Pending)
	}
	if ws.HeldDeletes > 0 {
		pending += fmt.Sprintf(", %d delete(s) wait for an answer", ws.HeldDeletes)
	}
	if ws.Connection != "connected" && ws.ConnectionNote != "" {
		pending += ", connection lost: " + ws.ConnectionNote
	}
	lines = append(lines, "pending    "+pending)
	if len(ws.Problems) == 0 {
		lines = append(lines, "problems   none")
	} else {
		lines = append(lines, fmt.Sprintf("problems   %d: %s (%s)", len(ws.Problems), ws.Problems[0].Path, ws.Problems[0].Kind))
	}
	return lines
}

func syncFilesText(n int) string {
	return fmt.Sprintf("%d file(s)", n)
}

// eventsLine is the status line about the file events (part 4, 7.8); probeMin is watch.probeMin of the config.
func eventsLine(ws state.WatchState, now time.Time, probeMin int) string {
	switch {
	case ws.Mode == "poll" && ws.ModeReason == "":
		return "events     off (watch.mode is poll)"
	case ws.ModeReason != "":
		since := ""
		if t, err := time.Parse(time.RFC3339, ws.ModeSince); err == nil {
			since = " since " + t.Local().Format("15:04")
		}
		return fmt.Sprintf("events     FAILED%s (%s): using poll; next check within %d min", since, ws.ModeReason, probeMin)
	}
	if t, err := time.Parse(time.RFC3339, ws.LastProbe); err == nil {
		return fmt.Sprintf("events     ok (probe %s)", agoText(now, t))
	}
	return "events     ok"
}
