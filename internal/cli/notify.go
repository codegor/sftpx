package cli

import (
	"fmt"
	"os"
	"strings"
	"time"
	"unicode/utf16"

	"sftpx/internal/clock"
)

const (
	toastTitle     = "SFTP for Claude Code"
	toastMaxUnits  = 255
	toastQueueSize = 16
	toastWindow    = 10 * time.Second
	toastShownMax  = 3
	toastRepeat    = 60 * time.Second
	// toastDrain bounds how long a stopping watch waits for its queued toasts to reach the system.
	toastDrain = 2 * time.Second
	// toastSettle bounds how long a background watch that stopped on an error keeps its process (and so its tray
	// icon) for the stop balloon to be shown: that balloon is the only signal a background watch gives.
	toastSettle = 10 * time.Second
)

// toastFunc shows one balloon; warn picks the warning icon. A nil toastFunc means "no toast here" (Linux): only the
// log, status and terminal.
type toastFunc func(title, body string, warn bool) error

// toaster is where toasts go: show displays one, settle waits (at most limit) until the shown ones were closed.
type toaster struct {
	show   toastFunc
	settle func(limit time.Duration)
}

// chooseToaster is the one place that picks where toasts go: a file when SFTPX_TEST_TOAST_FILE is set (tests), the
// platform balloon otherwise. note gets the lines the platform wants in the log.
func chooseToaster(note func(string)) toaster {
	if path := os.Getenv("SFTPX_TEST_TOAST_FILE"); path != "" {
		return toaster{show: func(title, body string, _ bool) error {
			f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(f, "%s\t%s\n", title, body)
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			return err
		}}
	}
	return platformToaster(note)
}

type toastItem struct {
	kind, body string
}

// toastBucket counts the toasts of one kind in one toastWindow.
type toastBucket struct {
	start time.Time
	shown int
	held  int
}

// toastNotifier implements watch.Notifier. Toasts go through one queue and one worker, so a slow balloon never
// blocks the engine; a full queue drops the new toast (part 4, 9.2).
type toastNotifier struct {
	project     string
	clk         clock.Clock
	show        toastFunc
	settle      func(limit time.Duration)
	note        func(text string)
	queue       chan toastItem
	closing     chan chan struct{}
	buckets     map[string]*toastBucket
	seen        map[string]time.Time
	noted       bool
	stoppedSent bool
}

func newToastNotifier(project string, clk clock.Clock, to toaster, note func(string)) *toastNotifier {
	t := &toastNotifier{project: project, clk: clk, show: to.show, settle: to.settle, note: note,
		queue: make(chan toastItem, toastQueueSize), closing: make(chan chan struct{}),
		buckets: map[string]*toastBucket{}, seen: map[string]time.Time{}}
	go t.run()
	return t
}

func (t *toastNotifier) run() {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case it := <-t.queue:
			t.handle(t.clk.Now(), it)
		case <-tick.C:
			t.flush(t.clk.Now())
		case done := <-t.closing:
			t.drain()
			close(done)
			return
		}
	}
}

// drain shows what is still queued and the held counts of the open windows: the last toasts of a run (often the
// stop) must not be lost because the process ends.
func (t *toastNotifier) drain() {
	for {
		select {
		case it := <-t.queue:
			t.handle(t.clk.Now(), it)
		default:
			t.flush(time.Time{})
			return
		}
	}
}

// Close shows the queued toasts and ends the worker, waiting at most limit. Later toasts are dropped.
func (t *toastNotifier) Close(limit time.Duration) {
	done := make(chan struct{})
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case t.closing <- done:
	case <-timer.C:
		return
	}
	select {
	case <-done:
	case <-timer.C:
	}
}

// Settle keeps the process (and so its tray icon) until a shown stop balloon was closed, at most limit. Call it
// after Close; it does nothing when no stop toast was shown.
func (t *toastNotifier) Settle(limit time.Duration) {
	if t.stoppedSent && t.settle != nil {
		t.settle(limit)
	}
}

func (t *toastNotifier) post(kind, body string) {
	if t.show == nil {
		return
	}
	select {
	case t.queue <- toastItem{kind: kind, body: body}:
	default:
	}
}

// handle shows the first toastShownMax of a kind in a window, counts the rest, and skips a body that was shown
// less than toastRepeat ago.
func (t *toastNotifier) handle(now time.Time, it toastItem) {
	t.flush(now)
	if at, ok := t.seen[it.body]; ok && now.Sub(at) < toastRepeat {
		return
	}
	t.seen[it.body] = now
	b := t.buckets[it.kind]
	if b == nil {
		b = &toastBucket{start: now}
		t.buckets[it.kind] = b
	}
	if b.shown < toastShownMax {
		b.shown++
		t.send(it.kind, it.body)
		return
	}
	b.held++
}

// flush ends the windows that are over: the held toasts of a window become one line. A zero now ends them all.
func (t *toastNotifier) flush(now time.Time) {
	for kind, b := range t.buckets {
		if !now.IsZero() && now.Sub(b.start) < toastWindow {
			continue
		}
		if b.held > 0 {
			t.send(kind, fmt.Sprintf("%s: %d more %s. Run: sftpx status", t.project, b.held, moreWord(kind)))
		}
		delete(t.buckets, kind)
	}
	for body, at := range t.seen {
		if !now.IsZero() && now.Sub(at) >= toastRepeat {
			delete(t.seen, body)
		}
	}
}

func moreWord(kind string) string {
	switch kind {
	case "conflict":
		return "conflicts"
	case "permission":
		return "permission problems"
	case "mode":
		return "mode changes"
	case "held":
		return "held deletes"
	}
	return "stops"
}

func (t *toastNotifier) send(kind, body string) {
	body = toastText(body)
	err := t.show(toastTitle, body, kind != "mode")
	if err == nil && kind == "stopped" {
		t.stoppedSent = true
	}
	if err != nil && !t.noted {
		t.noted = true
		if t.note != nil {
			t.note("note: no toast: " + err.Error())
		}
	}
}

// Conflict, Problem, DeletesHeld, Mode and Stopped are the watch.Notifier calls. Each one is a short line that names
// the project first and the command to run next.
func (t *toastNotifier) Conflict(path string) {
	t.post("conflict", fmt.Sprintf("%s: conflict in %s. The server file changed. Run: sftpx diff \"%s\"", t.project, path, path))
}

func (t *toastNotifier) Problem(path, kind, text string) {
	if kind != "permission" {
		return
	}
	t.post("permission", fmt.Sprintf("%s: no permission to write %s on the server. Run: sftpx status", t.project, path))
}

func (t *toastNotifier) DeletesHeld(n int, why string) {
	t.post("held", fmt.Sprintf("%s: %d deletes held, no window to ask in. Run: sftpx up --delete to apply them", t.project, n))
}

func (t *toastNotifier) Mode(text string) { t.post("mode", text) }

func (t *toastNotifier) Stopped(text string) { t.post("stopped", text) }

// toastText makes the body fit a balloon: control characters become "?", and at most 255 UTF-16 units remain, the
// last one an ellipsis when the text was cut (part 4, 9.1).
func toastText(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return '?'
		}
		return r
	}, s)
	units := utf16.Encode([]rune(s))
	if len(units) <= toastMaxUnits {
		return s
	}
	return string(utf16.Decode(units[:toastMaxUnits-1])) + "…"
}
