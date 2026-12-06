//go:build linux

package term

import (
	"io"
	"os"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

type fdInput struct {
	fd int
}

func (f fdInput) Read(wait time.Duration) ([]byte, error) {
	fds := []unix.PollFd{{Fd: int32(f.fd), Events: unix.POLLIN}}
	n, err := unix.Poll(fds, int(wait/time.Millisecond))
	if err == unix.EINTR {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, nil
	}
	buf := make([]byte, 64)
	m, err := unix.Read(f.fd, buf)
	if err == unix.EINTR || err == unix.EAGAIN {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if m == 0 {
		return nil, io.EOF
	}
	return buf[:m], nil
}

func open(in, out *os.File, _ string) (*Session, error) {
	if t := os.Getenv("TERM"); t == "" || t == "dumb" {
		return nil, &NoRawError{Reason: `TERM is "dumb" or not set, so this terminal cannot show the picker: set TERM (for example TERM=xterm)`}
	}
	fd := int(in.Fd())
	old, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		return nil, ErrNotTerminal
	}
	raw := *old
	raw.Lflag &^= unix.ICANON | unix.ECHO | unix.ISIG | unix.IEXTEN
	raw.Iflag &^= unix.ICRNL | unix.IXON
	raw.Cc[unix.VMIN] = 1
	raw.Cc[unix.VTIME] = 0
	if err := unix.IoctlSetTermios(fd, unix.TCSETS, &raw); err != nil {
		return nil, ErrNotTerminal
	}
	var once sync.Once
	restore := func() {
		once.Do(func() { unix.IoctlSetTermios(fd, unix.TCSETS, old) })
	}
	size := func() (int, int) {
		ws, err := unix.IoctlGetWinsize(int(out.Fd()), unix.TIOCGWINSZ)
		if err != nil || ws.Col == 0 || ws.Row == 0 {
			return envSize()
		}
		return int(ws.Col), int(ws.Row)
	}
	_, noColor := os.LookupEnv("NO_COLOR")
	keys := NewANSIKeys(fdInput{fd: fd})
	return &Session{Keys: keys, Screen: NewANSIScreen(out, size, noColor), Close: restore}, nil
}
