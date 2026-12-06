package watch

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"

	"sftpx/internal/clock"
	"sftpx/internal/scan"
)

const pollMaxFails = 20

var errPollGone = errors.New("the folder could not be scanned 20 times in a row")

type Poll struct {
	Interval time.Duration
	Scan     func() ([]scan.Entry, error)
	Clock    clock.Clock

	events   chan Event
	errs     chan SourceError
	stop     chan struct{}
	stopOnce sync.Once
	prev     map[string]pollSig
	fails    int
	overflow bool
}

type pollSig struct {
	typ   byte
	size  int64
	mtime float64
}

func (p *Poll) Mode() string { return "poll" }

func (p *Poll) Events() <-chan Event { return p.events }

func (p *Poll) Errors() <-chan SourceError { return p.errs }

// Start takes the first scan as the baseline: no events for what exists already.
func (p *Poll) Start(ctx context.Context) error {
	entries, err := p.Scan()
	if err != nil {
		return err
	}
	p.events = make(chan Event, hubBuffer)
	p.errs = make(chan SourceError, 1)
	p.stop = make(chan struct{})
	p.prev = snapshot(entries)
	t := p.Clock.NewTicker(p.Interval)
	go p.loop(ctx, t)
	return nil
}

func (p *Poll) loop(ctx context.Context, t clock.Ticker) {
	defer close(p.events)
	defer close(p.errs)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-p.stop:
			return
		case <-t.C:
			if !p.tick() {
				return
			}
		}
	}
}

// tick scans and reports the differences. It returns false when the source must end.
func (p *Poll) tick() bool {
	entries, err := p.Scan()
	if err != nil {
		p.fails++
		if p.fails >= pollMaxFails {
			select {
			case p.errs <- SourceError{Mode: "poll", Err: errPollGone}:
			default:
			}
			return false
		}
		return true
	}
	p.fails = 0
	cur := snapshot(entries)
	var paths []string
	for path := range cur {
		paths = append(paths, path)
	}
	for path := range p.prev {
		if _, ok := cur[path]; !ok {
			paths = append(paths, path)
		}
	}
	sort.Strings(paths)
	for _, path := range paths {
		old, had := p.prev[path]
		now, has := cur[path]
		switch {
		case !had && has:
			p.send(Event{Path: path, Kind: Create})
		case had && !has:
			p.send(Event{Path: path, Kind: Remove})
		case had && has && old != now:
			p.send(Event{Path: path, Kind: Write})
		}
	}
	p.prev = cur
	if p.overflow {
		select {
		case p.events <- Event{Overflow: true}:
			p.overflow = false
		default:
		}
	}
	return true
}

func (p *Poll) send(ev Event) {
	select {
	case p.events <- ev:
	default:
		p.overflow = true
	}
}

func (p *Poll) Close() error {
	p.stopOnce.Do(func() {
		if p.stop != nil {
			close(p.stop)
		}
	})
	return nil
}

func snapshot(entries []scan.Entry) map[string]pollSig {
	m := make(map[string]pollSig, len(entries))
	for _, e := range entries {
		m[e.Path] = pollSig{typ: e.Type, size: e.Size, mtime: e.Mtime}
	}
	return m
}
