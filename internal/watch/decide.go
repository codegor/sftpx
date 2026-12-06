package watch

import (
	"math"

	"sftpx/internal/scan"
	"sftpx/internal/state"
	"sftpx/internal/xfer"
)

type Action int

const (
	ActNone     Action = iota // nothing to send: dropped and advanced
	ActSkip                   // a watch switch is off: advanced, logged
	ActHold                   // open conflict: not advanced, counted as a conflict
	ActSend                   // upload the local file
	ActEcho                   // the server already has this content: manifest set, not sent
	ActDelete                 // delete on the server (through the delete gate when too many)
	ActForget                 // gone on both sides: the manifest record goes
	ActConflict               // the server changed or differs: nothing sent, path advanced
)

// Input is one path's facts: the local disk (second stat), the server answer and the manifest record.
type Input struct {
	Local       scan.Entry
	LocalHere   bool
	Synced      bool
	Manifest    state.Rec
	HasManifest bool
	Server      xfer.ServerFile
	ServerHere  bool
	Held        bool
}

type Verdict struct {
	Action Action
	Note   string
	Reason string
}

const (
	reasonFolder    = "the server has a folder or link here"
	reasonChanged   = "server changed since last sync"
	reasonDelete    = "server changed since last sync (delete not sent)"
	reasonNeverSync = "the server has a different file that was never synced"
)

// Decide is table 7.5 of part 3 for one path. Rules are tried in order; the first that applies decides.
func Decide(in Input, s Settings) Verdict {
	switch {
	case in.Held:
		return Verdict{Action: ActHold}
	case in.LocalHere && in.Local.Type != 'f':
		return Verdict{Action: ActNone}
	case !in.LocalHere:
		return decideGone(in, s)
	}
	create := !in.Synced
	if create && !s.Create {
		return Verdict{Action: ActSkip, Note: "watch.create is off"}
	}
	if !create && !s.Update {
		return Verdict{Action: ActSkip, Note: "watch.update is off"}
	}
	if !in.ServerHere {
		return Verdict{Action: ActSend}
	}
	if in.Server.Kind != 'f' {
		return Verdict{Action: ActConflict, Reason: reasonFolder}
	}
	if sameExact(in.Server, in.Local) {
		return Verdict{Action: ActEcho}
	}
	if in.HasManifest {
		if !sameMeta(in.Server.Size, in.Server.Mtime, in.Manifest.Size, in.Manifest.Mtime, s.TolSec) {
			return Verdict{Action: ActConflict, Reason: reasonChanged}
		}
		return Verdict{Action: ActSend}
	}
	return Verdict{Action: ActConflict, Reason: reasonNeverSync}
}

func decideGone(in Input, s Settings) Verdict {
	if !in.HasManifest {
		return Verdict{Action: ActNone}
	}
	if !s.Delete {
		return Verdict{Action: ActSkip, Note: "watch.delete is off"}
	}
	if !in.ServerHere {
		return Verdict{Action: ActForget}
	}
	if in.Server.Kind != 'f' {
		return Verdict{Action: ActConflict, Reason: reasonFolder}
	}
	if !sameMeta(in.Server.Size, in.Server.Mtime, in.Manifest.Size, in.Manifest.Mtime, s.TolSec) {
		return Verdict{Action: ActConflict, Reason: reasonDelete}
	}
	return Verdict{Action: ActDelete}
}

// sameMeta: equal sizes and mtimes within the tolerance (both edges included).
func sameMeta(sizeA int64, mtimeA float64, sizeB int64, mtimeB float64, tol float64) bool {
	return sizeA == sizeB && math.Abs(mtimeA-mtimeB) <= tol
}

// sameExact is the echo test. down writes the server's whole-second mtime onto the local file, so only that
// exact match is an echo. Within the tolerance it is not: after our own upload the server holds the whole
// second of the sent file, and a second save in that same tolerance window has the same size.
func sameExact(srv xfer.ServerFile, loc scan.Entry) bool {
	return srv.Size == loc.Size && loc.Mtime == srv.Mtime && loc.Mtime == math.Trunc(loc.Mtime)
}
