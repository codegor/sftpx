package cli

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"sftpx/internal/xfer"
)

const (
	progressWidth    = 79
	progressInterval = 100 * time.Millisecond
	heartbeat        = 30 * time.Second
)

// progress shows a transfer. On a terminal it redraws one line with \r; in a pipe it prints one
// line per finished file and a heartbeat when nothing finished for a while.
type progress struct {
	mu        sync.Mutex
	out       io.Writer
	errw      io.Writer
	tty       bool
	quiet     bool
	colour    bool
	dir       xfer.Direction
	stream    bool
	files     int
	total     int64
	moved     int64
	done      int
	last      string
	lastLen   int
	active    bool
	drawn     time.Time
	lastEvent time.Time
	finished  bool
	stopCh    chan struct{}
	now       func() time.Time
}

func newProgress(out, errw io.Writer, dir xfer.Direction, plan xfer.Plan, quiet bool) *progress {
	p := &progress{
		out:       out,
		errw:      errw,
		dir:       dir,
		stream:    plan.Mode == "stream",
		files:     len(plan.Send),
		total:     sumItems(plan.Send),
		quiet:     quiet,
		colour:    colorOn(errw),
		lastEvent: time.Now(),
		stopCh:    make(chan struct{}),
		now:       time.Now,
	}
	p.tty = !quiet && isTerminal(out)
	if !p.tty && !quiet {
		go p.heartbeatLoop()
	}
	return p
}

func (p *progress) heartbeatLoop() {
	t := time.NewTicker(heartbeat)
	defer t.Stop()
	for {
		select {
		case <-p.stopCh:
			return
		case <-t.C:
			p.heartbeat(p.now())
		}
	}
}

// heartbeat prints the "still working" line when no file has finished for heartbeat time. now is a
// parameter so the tests can run it with a fake clock.
func (p *progress) heartbeat(now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.finished || now.Sub(p.lastEvent) < heartbeat {
		return
	}
	fmt.Fprintf(p.out, "... still working: %s so far\n", humanSize(p.moved))
	p.lastEvent = now
}

func (p *progress) bytes(n int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.moved += n
	if p.tty {
		p.drawLocked(false)
	}
}

func (p *progress) file(path string, size int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.done++
	p.last = path
	p.lastEvent = p.now()
	if p.quiet {
		return
	}
	if p.tty {
		p.drawLocked(true)
		return
	}
	verb := "sent"
	if p.dir == xfer.Down {
		verb = "got"
	}
	fmt.Fprintf(p.out, "%s %s  %s\n", verb, path, humanSize(size))
}

// problem prints a per-file line on stderr at once. The progress line is cleared first.
func (p *progress) problem(f xfer.Failure) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.clearLocked()
	if f.Line == "" {
		return
	}
	line := f.Line
	if p.colour && f.Kind != "note" {
		line = "\x1b[31m" + line + "\x1b[0m"
	}
	fmt.Fprintln(p.errw, line)
}

func (p *progress) text(s string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.clearLocked()
	fmt.Fprintln(p.errw, "server: "+s)
}

// finish stops the heartbeat and removes the progress line; the caller prints the end line.
func (p *progress) finish() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.finished {
		return
	}
	p.finished = true
	p.clearLocked()
	close(p.stopCh)
}

// clearLocked blanks the progress line. lastLen is kept: a later line is padded to the longest one.
func (p *progress) clearLocked() {
	if p.tty && p.active {
		fmt.Fprintf(p.out, "\r%s\r", strings.Repeat(" ", p.lastLen))
	}
	p.active = false
}

func (p *progress) drawLocked(force bool) {
	if !force && p.now().Sub(p.drawn) < progressInterval {
		return
	}
	p.drawn = p.now()
	line := p.lineText()
	n := utf8.RuneCountInString(line)
	pad := strings.Repeat(" ", max(0, p.lastLen-n))
	p.lastLen = max(p.lastLen, n)
	fmt.Fprint(p.out, "\r"+line+pad)
	p.active = true
}

func (p *progress) lineText() string {
	up, down := arrows()
	verb, arrow := "uploading", up
	if p.dir == xfer.Down {
		verb, arrow = "downloading", down
	}
	var text string
	if p.stream {
		text = fmt.Sprintf("%s %d/%d  %s  %s %s", verb, p.done, p.files, humanSize(p.moved), arrow, p.last)
	} else {
		pct := 0
		if p.total > 0 {
			pct = int(p.moved * 100 / p.total)
		}
		if !p.finished && pct > 99 {
			pct = 99
		}
		text = fmt.Sprintf("%s [%3d%%] %d/%d  %s / %s  %s %s", verb, pct, p.done, p.files,
			humanSize(p.moved), humanSize(p.total), arrow, p.last)
	}
	return shortenMiddle(text, progressWidth)
}

// shortenMiddle cuts the middle of s with an ellipsis so that it fits in width columns.
func shortenMiddle(s string, width int) string {
	r := []rune(s)
	if len(r) <= width {
		return s
	}
	keep := width - 1
	head := keep / 2
	tail := keep - head
	return string(r[:head]) + "…" + string(r[len(r)-tail:])
}
