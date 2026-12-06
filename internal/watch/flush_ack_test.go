package watch

import (
	"testing"
	"time"

	"sftpx/internal/state"
)

// A wait request is acknowledged only by a batch that started after the request and ended without a
// whole-batch failure, with nothing queued (part 4, 5.3).
func TestFlushAckNeedsASuccessfulBatchAfterTheRequest(t *testing.T) {
	r := newRig(t)
	now := time.Now()
	id, err := state.RequestFlush(r.root, 1234, now)
	if err != nil {
		t.Fatal(err)
	}
	r.e.serviceFlush(now)
	if !r.e.batcher.Queued() || len(r.e.flushed) != 0 {
		t.Fatal("the request must kick a batch and not acknowledge yet")
	}

	r.e.batches = 1
	r.e.batcher.Take()
	r.e.applyBatch(now, jobResult{kind: "batch", n: 1, failed: true, reason: "connection lost"})
	r.e.serviceFlush(now)
	if len(r.e.flushed) != 0 {
		t.Fatal("a failed batch acknowledged the request")
	}
	r.e.writeState()
	if ws, err := state.ReadWatchState(r.root); err != nil || ws.Idle {
		t.Fatalf("state with a requeued scan must not be idle: idle %v err %v", ws.Idle, err)
	}

	r.e.batcher.Take()
	r.e.batches = 2
	r.e.applyBatch(now, jobResult{kind: "batch", n: 2})
	r.e.serviceFlush(now)
	if len(r.e.flushed) != 1 || r.e.flushed[0] != id {
		t.Fatalf("flushed = %v, want [%s]", r.e.flushed, id)
	}
}

// A batch that was already running when the request came does not count: only the next one proves the save.
func TestFlushAckIgnoresABatchThatStartedBeforeTheRequest(t *testing.T) {
	r := newRig(t)
	now := time.Now()
	if _, err := state.RequestFlush(r.root, 1234, now); err != nil {
		t.Fatal(err)
	}
	r.e.batches = 3
	r.e.serviceFlush(now)
	r.e.batcher.Take()
	r.e.applyBatch(now, jobResult{kind: "batch", n: 3})
	r.e.serviceFlush(now)
	if len(r.e.flushed) != 0 {
		t.Fatal("a batch that started before the request acknowledged it")
	}
}
