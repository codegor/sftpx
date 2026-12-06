package cli

import (
	"context"
	"time"

	"sftpx/internal/transport"
	"sftpx/internal/xfer"
)

// connServer is the watch's remote side: one Conn for every batch, check and delete.
type connServer struct {
	conn      *transport.Conn
	localRoot string
	closed    chan error
}

func newConnServer(rem transport.Remote, localRoot string) *connServer {
	s := &connServer{localRoot: localRoot, closed: make(chan error, 16)}
	s.conn = transport.NewConn(rem, transport.ConnEvents{OnClosed: func(err error) {
		select {
		case s.closed <- err:
		default:
		}
	}})
	return s
}

func (s *connServer) Check(ctx context.Context, paths []string) (xfer.CheckResult, error) {
	return xfer.Check(ctx, s.conn, paths)
}

func (s *connServer) Upload(ctx context.Context, p xfer.Plan, h xfer.Hooks) (xfer.Result, error) {
	return xfer.Upload(ctx, s.conn, s.localRoot, p, h)
}

func (s *connServer) Redial(ctx context.Context) error {
	dctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return s.conn.Dial(dctx)
}

func (s *connServer) Connected() bool { return s.conn.Alive() }

func (s *connServer) Closed() <-chan error { return s.closed }

func (s *connServer) Describe() string { return s.conn.Describe() }

func (s *connServer) User() string { return s.conn.User() }

func (s *connServer) ServerPID() int { return s.conn.ServerPID() }
