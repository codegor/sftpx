//go:build windows

package term

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Git Bash: stdin is a pipe that mintty fills, so the console calls fail. Raw mode goes through stty, which
// reaches the pty through the inherited stdin; keys are read from the pipe with PeekNamedPipe.

var procPeekNamedPipe = kernel32.NewProc("PeekNamedPipe")

const (
	errBrokenPipe = syscall.Errno(109)
	mintyHint     = "keys not arriving? type q and Enter to quit, then use: winpty sftpx browse  or  sftpx browse --plain"
	mintyNoRaw    = `this terminal cannot deliver single keys to a native program (Git Bash needs stty). Use Windows Terminal, run "winpty sftpx browse", or use: sftpx browse [path] --plain`
)

type sttyTool struct {
	path string
	in   *os.File
}

func (s sttyTool) run(args ...string) (string, error) {
	var out bytes.Buffer
	cmd := exec.Command(s.path, args...)
	cmd.Stdin = s.in
	cmd.Stdout = &out
	err := cmd.Run()
	return out.String(), err
}

func openMintty(in, out *os.File, stty string) (*Session, error) {
	if stty == "" {
		stty = "stty"
	}
	tool := sttyTool{path: stty, in: in}
	saved, err := tool.run("-g")
	saved = strings.TrimSpace(saved)
	if err != nil || saved == "" {
		return nil, &NoRawError{Reason: mintyNoRaw}
	}
	var once sync.Once
	restore := func() {
		once.Do(func() { tool.run(saved) })
	}
	if _, err := tool.run("-icanon", "-echo", "-isig", "-ixon", "-icrnl"); err != nil {
		restore()
		return nil, &NoRawError{Reason: mintyNoRaw}
	}
	// stty can exit 0 and change nothing; the listing shows whether the raw mode took.
	if report, err := tool.run("-a"); err != nil || !parseSttyFlags(report) {
		restore()
		return nil, &NoRawError{Reason: mintyNoRaw}
	}
	size := &sttySize{tool: tool}
	return &Session{
		Keys:   NewANSIKeys(pipeInput{h: windows.Handle(in.Fd())}),
		Screen: NewANSIScreen(out, size.get, os.Getenv("NO_COLOR") != ""),
		Close:  restore,
		Hint:   mintyHint,
	}, nil
}

// sttySize asks stty for the size at most once a second: each answer is a process start.
type sttySize struct {
	tool       sttyTool
	cols, rows int
	at         time.Time
}

func (s *sttySize) get() (int, int) {
	if !s.at.IsZero() && time.Since(s.at) < time.Second && s.cols > 0 {
		return s.cols, s.rows
	}
	s.at = time.Now()
	if text, err := s.tool.run("size"); err == nil {
		if rows, cols, ok := parseSttySize(text); ok {
			s.rows, s.cols = rows, cols
			return cols, rows
		}
	}
	if s.cols > 0 {
		return s.cols, s.rows
	}
	return envSize()
}

// pipeInput hands out the bytes waiting in the pipe. It polls every 10 ms within wait, so it never blocks.
type pipeInput struct {
	h windows.Handle
}

func (p pipeInput) Read(wait time.Duration) ([]byte, error) {
	deadline := time.Now().Add(wait)
	for {
		avail, err := peekPipe(p.h)
		if err != nil {
			return nil, err
		}
		if avail > 0 {
			buf := make([]byte, min(avail, 64))
			var got uint32
			if err := windows.ReadFile(p.h, buf, &got, nil); err != nil {
				if errors.Is(err, errBrokenPipe) {
					return nil, io.EOF
				}
				return nil, err
			}
			return buf[:got], nil
		}
		left := time.Until(deadline)
		if left <= 0 {
			return nil, nil
		}
		time.Sleep(min(10*time.Millisecond, left))
	}
}

func peekPipe(h windows.Handle) (int, error) {
	var avail uint32
	r, _, err := procPeekNamedPipe.Call(uintptr(h), 0, 0, 0, uintptr(unsafe.Pointer(&avail)), 0)
	if r == 0 {
		if errors.Is(err, errBrokenPipe) {
			return 0, io.EOF
		}
		return 0, err
	}
	return int(avail), nil
}
