package state

import (
	"encoding/json"
	"errors"
	"os"
	"time"
)

var ErrNoWatchState = errors.New("no watch state yet")

type WatchProblem struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
	Text string `json:"text"`
}

// WatchState is lock/state.json: what status, ps, ui and wait read from a running watch.
type WatchState struct {
	PID            int            `json:"pid"`
	Started        string         `json:"started"`
	Updated        string         `json:"updated"`
	Seq            int64          `json:"seq"`
	Mode           string         `json:"mode"`
	ModeReason     string         `json:"modeReason"`
	ModeSince      string         `json:"modeSince"`
	Connection     string         `json:"connection"`
	ConnectionNote string         `json:"connectionNote"`
	ServerPID      int            `json:"serverPid"`
	Batches        int            `json:"batches"`
	SentFiles      int            `json:"sentFiles"`
	LastBatch      string         `json:"lastBatch"`
	LastSync       string         `json:"lastSync"`
	LastSyncFiles  int            `json:"lastSyncFiles"`
	Pending        int            `json:"pending"`
	HeldDeletes    int            `json:"heldDeletes"`
	Idle           bool           `json:"idle"`
	Conflicts      int            `json:"conflicts"`
	Problems       []WatchProblem `json:"problems"`
	Phase          string         `json:"phase"`
	PhaseN         int            `json:"phaseN"`
	BaseSame       int            `json:"baseSame"`
	BaseOld        int            `json:"baseOld"`
	RemoteMissing  bool           `json:"remoteMissing"`
	LastProbe      string         `json:"lastProbe"`
	ProbeNote      string         `json:"probeNote"`
	Flushed        []string       `json:"flushed"`
}

// WriteWatchState writes the state through a temp file and a rename. On Windows the rename can fail while
// a reader has the file open; the caller retries later.
func WriteWatchState(root string, ws WatchState, now time.Time) error {
	ws.Updated = now.Format(time.RFC3339)
	data, err := json.MarshalIndent(ws, "", "  ")
	if err != nil {
		return err
	}
	dir := lockDir(root)
	tmp, err := os.CreateTemp(dir, "state-*.tmp")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(append(data, '\n'))
	cerr := tmp.Close()
	if werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmp.Name(), LockPath(root, "state.json"))
	}
	if werr != nil {
		os.Remove(tmp.Name())
	}
	return werr
}

// ReadWatchState reads lock/state.json. A missing, empty or partial file is ErrNoWatchState; the caller retries once.
func ReadWatchState(root string) (WatchState, error) {
	data, err := os.ReadFile(LockPath(root, "state.json"))
	if err != nil {
		return WatchState{}, ErrNoWatchState
	}
	var ws WatchState
	if err := json.Unmarshal(data, &ws); err != nil {
		return WatchState{}, ErrNoWatchState
	}
	return ws, nil
}
