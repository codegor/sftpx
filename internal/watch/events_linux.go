//go:build linux

package watch

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"
)

const inotifyMask = unix.IN_CREATE | unix.IN_DELETE | unix.IN_MODIFY | unix.IN_CLOSE_WRITE |
	unix.IN_MOVED_FROM | unix.IN_MOVED_TO | unix.IN_ATTRIB | unix.IN_DELETE_SELF |
	unix.IN_MOVE_SELF | unix.IN_DONT_FOLLOW | unix.IN_ONLYDIR

type rawInotify struct {
	Wd     int32
	Mask   uint32
	Cookie uint32
	Name   string
}

// parseInotify splits a read of an inotify descriptor into its records.
func parseInotify(buf []byte) []rawInotify {
	var out []rawInotify
	for len(buf) >= unix.SizeofInotifyEvent {
		wd := int32(binary.LittleEndian.Uint32(buf[0:4]))
		mask := binary.LittleEndian.Uint32(buf[4:8])
		cookie := binary.LittleEndian.Uint32(buf[8:12])
		n := int(binary.LittleEndian.Uint32(buf[12:16]))
		if 16+n > len(buf) {
			break
		}
		name := ""
		if n > 0 {
			raw := buf[16 : 16+n]
			for i, c := range raw {
				if c == 0 {
					raw = raw[:i]
					break
				}
			}
			name = string(raw)
		}
		out = append(out, rawInotify{Wd: wd, Mask: mask, Cookie: cookie, Name: name})
		buf = buf[16+n:]
	}
	return out
}

type inotifySource struct {
	root   string
	skip   func(rel string, isDir bool) bool
	fd     int
	pipe   [2]int
	wds    map[int32]string
	events chan Event
	errs   chan SourceError
	stop   chan struct{}
	once   sync.Once
	done   chan struct{}
	over   bool
}

// NewNativeSource watches the tree below root with inotify. skip says which folders are not watched.
func NewNativeSource(root string, skip func(rel string, isDir bool) bool) Source {
	return &inotifySource{root: root, skip: skip, wds: map[int32]string{}, stop: make(chan struct{}), done: make(chan struct{})}
}

func (s *inotifySource) Mode() string { return "events" }

func (s *inotifySource) Events() <-chan Event { return s.events }

func (s *inotifySource) Errors() <-chan SourceError { return s.errs }

func (s *inotifySource) Start(ctx context.Context) error {
	fd, err := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
	if err != nil {
		return fmt.Errorf("inotify is not available: %v", err)
	}
	if err := unix.Pipe2(s.pipe[:], unix.O_NONBLOCK|unix.O_CLOEXEC); err != nil {
		unix.Close(fd)
		return err
	}
	s.fd = fd
	s.events = make(chan Event, hubBuffer)
	s.errs = make(chan SourceError, 1)
	if err := s.addTree(""); err != nil {
		s.closeFds()
		return err
	}
	go s.loop()
	return nil
}

// addTree watches the folder rel and every folder below it that the skip function does not exclude.
func (s *inotifySource) addTree(rel string) error {
	top := filepath.Join(s.root, filepath.FromSlash(rel))
	return filepath.WalkDir(top, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !d.IsDir() {
			return nil
		}
		r, rerr := filepath.Rel(s.root, p)
		if rerr != nil {
			return rerr
		}
		r = filepath.ToSlash(r)
		if r == "." {
			r = ""
		}
		if r != "" && s.skip != nil && s.skip(r, true) {
			return filepath.SkipDir
		}
		return s.addWatch(r)
	})
}

func (s *inotifySource) addWatch(rel string) error {
	wd, err := unix.InotifyAddWatch(s.fd, filepath.Join(s.root, filepath.FromSlash(rel)), inotifyMask)
	if errors.Is(err, syscall.ENOSPC) {
		return fmt.Errorf("inotify watch limit reached (%d folders): raise fs.inotify.max_user_watches, or set \"watch.mode\": \"poll\" in .sftpx/config.json", len(s.wds))
	}
	if err != nil {
		return err
	}
	s.wds[int32(wd)] = rel
	return nil
}

func (s *inotifySource) loop() {
	defer close(s.done)
	defer close(s.events)
	defer close(s.errs)
	defer s.closeFds()
	buf := make([]byte, 64<<10)
	fds := []unix.PollFd{{Fd: int32(s.fd), Events: unix.POLLIN}, {Fd: int32(s.pipe[0]), Events: unix.POLLIN}}
	for {
		if _, err := unix.Poll(fds, -1); err != nil {
			if errors.Is(err, syscall.EINTR) {
				continue
			}
			s.fail(err)
			return
		}
		if fds[1].Revents != 0 {
			return
		}
		n, err := unix.Read(s.fd, buf)
		if errors.Is(err, syscall.EAGAIN) {
			continue
		}
		if err != nil {
			s.fail(err)
			return
		}
		for _, raw := range parseInotify(buf[:n]) {
			s.handle(raw)
		}
	}
}

func (s *inotifySource) fail(err error) {
	select {
	case s.errs <- SourceError{Mode: "events", Err: err}:
	default:
	}
}

func (s *inotifySource) closeFds() {
	unix.Close(s.fd)
	unix.Close(s.pipe[0])
	unix.Close(s.pipe[1])
}

func (s *inotifySource) send(ev Event) {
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

func (s *inotifySource) handle(raw rawInotify) {
	if raw.Mask&unix.IN_Q_OVERFLOW != 0 {
		s.send(Event{Overflow: true})
		return
	}
	folder, known := s.wds[raw.Wd]
	if raw.Mask&unix.IN_IGNORED != 0 {
		delete(s.wds, raw.Wd)
		return
	}
	if !known {
		return
	}
	rel := raw.Name
	if folder != "" {
		rel = path.Join(folder, raw.Name)
	}
	isDir := raw.Mask&unix.IN_ISDIR != 0
	if isDir && raw.Mask&(unix.IN_CREATE|unix.IN_MOVED_TO) != 0 {
		if s.skip == nil || !s.skip(rel, true) {
			s.addTree(rel)
			s.sendTree(rel)
		}
		return
	}
	switch {
	case raw.Mask&(unix.IN_CREATE|unix.IN_MOVED_TO) != 0:
		s.send(Event{Path: rel, Kind: Create})
	case raw.Mask&(unix.IN_DELETE|unix.IN_MOVED_FROM) != 0:
		s.send(Event{Path: rel, Kind: Remove})
	case raw.Mask&(unix.IN_MODIFY|unix.IN_CLOSE_WRITE|unix.IN_ATTRIB) != 0:
		s.send(Event{Path: rel, Kind: Write})
	}
}

// sendTree reports every entry of a folder that appeared (or moved in) before its watch existed.
func (s *inotifySource) sendTree(rel string) {
	top := filepath.Join(s.root, filepath.FromSlash(rel))
	filepath.WalkDir(top, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == top {
			return nil
		}
		r, rerr := filepath.Rel(s.root, p)
		if rerr == nil {
			s.send(Event{Path: filepath.ToSlash(r), Kind: Create})
		}
		return nil
	})
}

func (s *inotifySource) Close() error {
	s.once.Do(func() {
		if s.events != nil {
			unix.Write(s.pipe[1], []byte{1})
		}
	})
	return nil
}
