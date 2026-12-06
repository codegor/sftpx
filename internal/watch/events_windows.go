//go:build windows

package watch

import (
	"context"
	"encoding/binary"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

const (
	fileListDirectory = 0x0001
	fileShareAll      = 0x0007
	notifyFilter      = 0x0000005F
	actAdded          = 1
	actRemoved        = 2
	actModified       = 3
	actOldName        = 4
	actNewName        = 5
	notifyHeader      = 12
	cancelWait        = 2 * time.Second
)

// parseNotify decodes the FILE_NOTIFY_INFORMATION records of one read; n is the number of bytes the call
// returned. A read with no bytes means the buffer overflowed.
func parseNotify(buf []byte, n uint32) []Event {
	if n == 0 {
		return []Event{{Overflow: true}}
	}
	buf = buf[:min(int(n), len(buf))]
	var out []Event
	for off := 0; off+notifyHeader <= len(buf); {
		next := int(binary.LittleEndian.Uint32(buf[off:]))
		action := binary.LittleEndian.Uint32(buf[off+4:])
		nameLen := int(binary.LittleEndian.Uint32(buf[off+8:]))
		if off+notifyHeader+nameLen > len(buf) {
			break
		}
		units := make([]uint16, nameLen/2)
		for i := range units {
			units[i] = binary.LittleEndian.Uint16(buf[off+notifyHeader+2*i:])
		}
		name := strings.ReplaceAll(string(utf16.Decode(units)), `\`, "/")
		out = append(out, windowsEvent(action, name))
		if next == 0 {
			break
		}
		off += next
	}
	return out
}

func windowsEvent(action uint32, name string) Event {
	if hasShortName(name) {
		return Event{Overflow: true}
	}
	switch action {
	case actAdded, actNewName:
		return Event{Path: name, Kind: Create}
	case actRemoved, actOldName:
		return Event{Path: name, Kind: Remove}
	case actModified:
		return Event{Path: name, Kind: Write}
	}
	return Event{Overflow: true}
}

// hasShortName: a segment such as PROGRA~1 is an 8.3 name; the full scan finds the real name.
func hasShortName(name string) bool {
	for _, seg := range strings.Split(name, "/") {
		if i := strings.IndexByte(seg, '~'); i >= 0 && i+1 < len(seg) && seg[i+1] >= '0' && seg[i+1] <= '9' {
			return true
		}
	}
	return false
}

type winSource struct {
	root   string
	h      windows.Handle
	ev     windows.Handle
	ov     windows.Overlapped
	buf    []byte
	events chan Event
	errs   chan SourceError
	closed chan struct{}
	done   chan struct{}
	once   sync.Once
	over   bool
}

// NewNativeSource watches the whole tree below root with one ReadDirectoryChangesW handle. The skip
// function is not used here: the engine filter drops the ignored paths.
func NewNativeSource(root string, skip func(rel string, isDir bool) bool) Source {
	return &winSource{root: root, closed: make(chan struct{})}
}

func (s *winSource) Mode() string { return "events" }

func (s *winSource) Events() <-chan Event { return s.events }

func (s *winSource) Errors() <-chan SourceError { return s.errs }

// Start issues the first read before it returns: with a synchronous read inside the loop goroutine a change made
// right after Start could happen before the call is pending and would be lost.
func (s *winSource) Start(_ context.Context) error {
	name, err := windows.UTF16PtrFromString(s.root)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(name, fileListDirectory, fileShareAll, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OVERLAPPED, 0)
	if err != nil {
		return fmt.Errorf("cannot watch %s: %v", s.root, err)
	}
	ev, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		windows.CloseHandle(h)
		return fmt.Errorf("cannot watch %s: %v", s.root, err)
	}
	s.h, s.ev = h, ev
	s.buf = make([]byte, 64<<10)
	if err := s.arm(); err != nil {
		windows.CloseHandle(ev)
		windows.CloseHandle(h)
		return fmt.Errorf("cannot watch %s: %v", s.root, err)
	}
	s.events = make(chan Event, hubBuffer)
	s.errs = make(chan SourceError, 1)
	s.done = make(chan struct{})
	go s.loop()
	return nil
}

// arm starts the next asynchronous read into the buffer.
func (s *winSource) arm() error {
	windows.ResetEvent(s.ev)
	s.ov = windows.Overlapped{HEvent: s.ev}
	return windows.ReadDirectoryChanges(s.h, &s.buf[0], uint32(len(s.buf)), true, notifyFilter, nil, &s.ov, 0)
}

func (s *winSource) loop() {
	defer close(s.done)
	defer close(s.events)
	defer close(s.errs)
	for {
		var n uint32
		err := windows.GetOverlappedResult(s.h, &s.ov, &n, true)
		select {
		case <-s.closed:
			return
		default:
		}
		if err != nil {
			s.fail(fmt.Errorf("ReadDirectoryChangesW: %v", err))
			return
		}
		evs := parseNotify(s.buf, n)
		if err := s.arm(); err != nil {
			s.fail(fmt.Errorf("ReadDirectoryChangesW: %v", err))
			return
		}
		for _, ev := range evs {
			s.send(ev)
		}
	}
}

func (s *winSource) fail(err error) {
	select {
	case s.errs <- SourceError{Mode: "events", Err: err}:
	default:
	}
}

func (s *winSource) send(ev Event) {
	if s.over {
		select {
		case s.events <- Event{Overflow: true}:
			s.over = false
		default:
			return
		}
	}
	select {
	case s.events <- ev:
	default:
		s.over = true
	}
}

// Close cancels the pending read and waits up to 2 s for the loop to end.
func (s *winSource) Close() error {
	s.once.Do(func() {
		close(s.closed)
		if s.h == 0 {
			return
		}
		windows.CancelIoEx(s.h, nil)
		select {
		case <-s.done:
			windows.CloseHandle(s.ev)
			windows.CloseHandle(s.h)
		case <-time.After(cancelWait):
		}
	})
	return nil
}
