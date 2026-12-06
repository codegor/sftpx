package xfer

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strconv"

	"sftpx/internal/transport"
)

type ServerFile struct {
	Kind  byte
	Size  int64
	Mtime float64
}

type CheckResult struct {
	Files       map[string]ServerFile
	RootMissing bool
	Lost        bool
	ServerText  []string
	ExitCode    int
}

// Check asks the server for the size, mtime and kind of paths in one request. A missing remote folder is
// not an error: every path counts as absent (RootMissing).
func Check(ctx context.Context, rem transport.Remote, paths []string) (CheckResult, error) {
	var req bytes.Buffer
	if err := transport.WriteCheckHeader(&req, paths); err != nil {
		return CheckResult{}, err
	}
	res := CheckResult{Files: map[string]ServerFile{}}
	ended := false
	rw := &transport.RecordWriter{
		OnRecord: func(r transport.Record) {
			switch r.Kind {
			case "ST":
				if len(r.Fields) == 4 && len(r.Fields[0]) == 1 {
					size, _ := strconv.ParseInt(r.Fields[1], 10, 64)
					mtime, _ := strconv.ParseFloat(r.Fields[2], 64)
					res.Files[r.Fields[3]] = ServerFile{Kind: r.Fields[0][0], Size: size, Mtime: mtime}
				}
			case "ROOT":
				res.RootMissing = true
			case "END":
				ended = true
			}
		},
		OnText: func(s string) { res.ServerText = append(res.ServerText, s) },
	}
	err := rem.Run(ctx, transport.CheckScript(rem.Path()), &req, io.Discard, rw)
	rw.Flush()
	if te, ok := asTransportError(err); ok {
		res.ExitCode = te.ExitCode
	}
	if res.RootMissing {
		return res, nil
	}
	res.Lost = !ended
	return res, err
}

func asTransportError(err error) (*transport.Error, bool) {
	var te *transport.Error
	if errors.As(err, &te) {
		return te, true
	}
	return nil, false
}
