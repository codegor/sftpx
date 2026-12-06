package watch

import "time"

// post queues a change from another goroutine (Health). The loop applies it in runCtl, so the state file and the
// engine's fields are only touched by the loop.
func (e *Engine) post(f func(now time.Time)) {
	e.ctlMu.Lock()
	e.ctlQ = append(e.ctlQ, f)
	e.ctlMu.Unlock()
	select {
	case e.ctlWake <- struct{}{}:
	default:
	}
}

func (e *Engine) runCtl(now time.Time) {
	e.ctlMu.Lock()
	q := e.ctlQ
	e.ctlQ = nil
	e.ctlMu.Unlock()
	for _, f := range q {
		f(now)
	}
}

// SetMode records a mode switch; modeSince is the time of the switch.
func (e *Engine) SetMode(mode, reason string) {
	e.post(func(now time.Time) {
		if mode != e.mode || reason != e.modeReason {
			e.modeSince = now
		}
		e.mode, e.modeReason = mode, reason
		e.dirty = true
		e.writeState()
	})
}

// NoteProbe records the note of the last finished probe ("" = passed).
func (e *Engine) NoteProbe(note string) {
	e.post(func(now time.Time) {
		e.probeNote = note
		e.lastProbe = now
		e.dirty = true
		e.writeState()
	})
}

// Fail ends the watch cleanly with exit code 1 (watch.fallback "stop"). why is in the log line Health wrote.
func (e *Engine) Fail(why string) {
	e.post(func(now time.Time) {
		e.outcome.Failed = true
		e.requestStop(now)
	})
}
