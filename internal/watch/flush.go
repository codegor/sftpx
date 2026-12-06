package watch

import (
	"time"

	"sftpx/internal/state"
)

// staleFlushAge is how old a wait request may be before the engine deletes it (a crashed `sftpx wait`).
const staleFlushAge = 10 * time.Minute

// serviceFlush turns `wait` requests (lock/wait-<id>) into a kicked batch and acknowledges each one when a batch
// that started after the request ended without a whole-batch failure and nothing is queued (part 4, 5.3).
// A batch that started before the request proves nothing about the save, and a failed batch is retried, so
// neither acknowledges.
func (e *Engine) serviceFlush(now time.Time) {
	reqs, err := state.FlushRequests(e.d.Root)
	if err != nil {
		return
	}
	live := map[string]bool{}
	for _, r := range reqs {
		live[r.ID] = true
		if now.Sub(r.Modified) > staleFlushAge {
			state.ClearFlush(e.d.Root, r.ID)
			continue
		}
		if _, asked := e.flushNeed[r.ID]; asked || contains(e.flushed, r.ID) {
			continue
		}
		e.batcher.Kick(now)
		e.flushNeed[r.ID] = e.batches + 1
		e.dirty = true
	}
	idle := e.running == nil && len(e.jobs) == 0 && !e.batcher.Queued() && e.carry == 0
	for id, need := range e.flushNeed {
		switch {
		case !live[id]:
			delete(e.flushNeed, id)
		case idle && e.batchOK >= need:
			delete(e.flushNeed, id)
			e.flushed = append(e.flushed, id)
			e.dirty = true
		}
	}
	kept := e.flushed[:0]
	for _, id := range e.flushed {
		if live[id] {
			kept = append(kept, id)
		} else {
			e.dirty = true
		}
	}
	e.flushed = kept
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
