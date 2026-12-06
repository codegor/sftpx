package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const logMaxBytes = 1 << 20

// logSink writes the watch log and the terminal. Info goes to both, Problem to stderr and the log, Detail to the log only.
type logSink struct {
	mu        sync.Mutex
	file      *os.File
	out       io.Writer
	errw      io.Writer
	color     bool
	noteShown bool
	now       func() time.Time
}

func openLogSink(root string, out, errw io.Writer, color bool) *logSink {
	s := &logSink{out: out, errw: errw, color: color, now: time.Now}
	dir := filepath.Join(root, ".sftpx")
	path := filepath.Join(dir, "log")
	if info, err := os.Stat(path); err == nil && info.Size() > logMaxBytes {
		os.Rename(path, filepath.Join(dir, "log.1"))
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		fmt.Fprintf(errw, "note: cannot write .sftpx/log: %v\n", err)
		s.noteShown = true
		return s
	}
	s.file = f
	return s
}

func (s *logSink) Close() error {
	if s.file == nil {
		return nil
	}
	return s.file.Close()
}

func (s *logSink) Info(text string) {
	s.write(text, true, false)
}

func (s *logSink) Problem(text string) {
	s.write(text, false, true)
}

func (s *logSink) Detail(text string) {
	s.write(text, false, false)
}

// cleanText keeps one text on one line: control characters (a file name, a server text) become "?".
func cleanText(text string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return '?'
		}
		return r
	}, text)
}

func (s *logSink) write(text string, toOut, toErr bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	text = cleanText(text)
	if s.file != nil {
		line := now.Format("2006-01-02 15:04:05") + "  " + text + "\n"
		if _, err := s.file.WriteString(line); err != nil && !s.noteShown {
			s.noteShown = true
			fmt.Fprintf(s.errw, "note: cannot write .sftpx/log: %v\n", err)
		}
	}
	if !toOut && !toErr {
		return
	}
	shown := now.Format("15:04:05") + "  " + text
	if toErr {
		if s.color && strings.HasPrefix(text, "! ") {
			shown = "\x1b[31m" + shown + "\x1b[0m"
		}
		fmt.Fprintln(s.errw, shown)
		return
	}
	fmt.Fprintln(s.out, shown)
}
