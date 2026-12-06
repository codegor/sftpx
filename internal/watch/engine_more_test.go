package watch

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"sftpx/internal/state"
	"sftpx/internal/xfer"
)

// A case-only rename on a case-insensitive disk: lstat of the old name finds the new file, but the old name is
// gone. The delete of the old name must go out and nothing may wait.
func TestCaseOnlyRenameSendsTheNewNameAndDeletesTheOldOne(t *testing.T) {
	r := newRig(t)
	r.fs.fold = true
	r.fs.put("c.txt", 4, 100)
	r.batchOnce(t)
	r.fs.remove("c.txt")
	r.fs.put("C.txt", 4, 100)
	res := r.batchOnce(t)
	if res.requeue || r.log.has("waiting:") {
		t.Fatalf("the old name waits although it is gone: %v", r.log.lines)
	}
	plan := r.srv.last()
	if got := itemPaths(plan.Send); !reflect.DeepEqual(got, []string{"C.txt"}) {
		t.Fatalf("send = %v, want [C.txt]", got)
	}
	if got := itemPaths(plan.Delete); !reflect.DeepEqual(got, []string{"c.txt"}) {
		t.Fatalf("delete = %v, want [c.txt]", got)
	}
	if !r.srv.hasFile("C.txt") || r.srv.hasFile("c.txt") {
		t.Fatal("the server does not hold exactly the new name")
	}
	if _, ok := r.e.synced["c.txt"]; ok {
		t.Fatal("the old name is still pending")
	}
	if r.e.carry != 0 || r.e.batcher.Pending() != 0 {
		t.Fatalf("carry %d, pending %d: the batch never goes idle", r.e.carry, r.e.batcher.Pending())
	}
	n := r.srv.uploadCount()
	if again := r.batchOnce(t); again.requeue || r.srv.uploadCount() != n {
		t.Fatal("the next batch still has work")
	}
}

func TestCaseOnlyFolderRenameMovesTheWholeFolder(t *testing.T) {
	r := newRig(t)
	r.fs.fold = true
	r.fs.mkdir("d")
	r.fs.put("d/f.txt", 4, 100)
	r.batchOnce(t)
	r.fs.remove("d/f.txt")
	r.fs.remove("d")
	r.fs.mkdir("D")
	r.fs.put("D/f.txt", 4, 100)
	res := r.batchOnce(t)
	if res.requeue || r.log.has("waiting:") {
		t.Fatalf("a path of the renamed folder waits: %v", r.log.lines)
	}
	plan := r.srv.last()
	if !reflect.DeepEqual(itemPaths(plan.Send), []string{"D/f.txt"}) || !reflect.DeepEqual(itemPaths(plan.Delete), []string{"d/f.txt"}) {
		t.Fatalf("send %v, delete %v", itemPaths(plan.Send), itemPaths(plan.Delete))
	}
	if !reflect.DeepEqual(plan.Dirs, []string{"D"}) || !reflect.DeepEqual(plan.RmDirs, []string{"d"}) {
		t.Fatalf("dirs %v, rmdirs %v", plan.Dirs, plan.RmDirs)
	}
	if r.srv.hasDir("d") || !r.srv.hasDir("D") {
		t.Fatal("the server folders are not D only")
	}
}

// A folder replaced by a file of the same name: lstat below it fails with ENOTDIR, which is "absent".
func TestFolderReplacedByAFileDeletesItsChildren(t *testing.T) {
	r := newRig(t)
	r.fs.strict = true
	r.fs.mkdir("x")
	r.fs.put("x/a", 1, 100)
	r.fs.put("x/b", 1, 100)
	r.batchOnce(t)
	for _, p := range []string{"x/a", "x/b", "x"} {
		r.fs.remove(p)
	}
	r.fs.put("x", 3, 100)
	res := r.batchOnce(t)
	if res.requeue || res.failed || r.log.has("waiting:") {
		t.Fatalf("the old children wait: %v", r.log.lines)
	}
	if got := itemPaths(r.srv.last().Delete); !reflect.DeepEqual(got, []string{"x/a", "x/b"}) {
		t.Fatalf("delete = %v, want x/a and x/b", got)
	}
	if r.e.carry != 0 {
		t.Fatalf("carry = %d", r.e.carry)
	}
}

func TestAbsentRecheckScanErrorFailsTheBatchAndRetries(t *testing.T) {
	r := newRig(t)
	r.fs.put("a.txt", 4, 100)
	r.batchOnce(t)
	r.fs.remove("a.txt")
	r.clk.onSleep = func() { r.fs.scanErr = errors.New("permission denied") }
	res := r.batchOnce(t)
	r.clk.onSleep = nil
	if !res.failed || !r.log.has("! BATCH 2 FAILED: cannot scan the project (permission denied); retrying in 1 s") {
		t.Fatalf("lines: %v", r.log.lines)
	}
	if _, ok := r.e.synced["a.txt"]; !ok {
		t.Fatal("the path was advanced by a failed batch")
	}
	r.fs.scanErr = nil
	r.batchOnce(t)
	if r.srv.hasFile("a.txt") {
		t.Fatal("the delete never went out after the retry")
	}
}

// The Closed signal can arrive before the failed batch: the loss is counted once and both lines give one wait.
func TestLostConnectionClosedSignalFirstIsCountedOnce(t *testing.T) {
	r := newRig(t)
	r.fs.put("a.txt", 4, 100)
	r.srv.lostNext = true
	now := r.e.now()
	res := r.e.batch(context.Background(), job{kind: "batch", n: 1, mem: r.e.copyMem()})
	r.e.connectionLost(now, errors.New("ssh exited 255"))
	retryAt := r.e.retryAt
	if r.e.failures != 1 || retryAt.Sub(now) != time.Second {
		t.Fatalf("after the Closed signal: failures %d, retry in %s", r.e.failures, retryAt.Sub(now))
	}
	r.e.applyBatch(now, res)
	if r.e.failures != 1 {
		t.Fatalf("failures = %d after the failed batch of the same loss, want 1", r.e.failures)
	}
	if !r.e.retryAt.Equal(retryAt) {
		t.Fatalf("retryAt moved from %s to %s", retryAt, r.e.retryAt)
	}
	if n := r.log.count("! CONNECTION LOST"); n != 1 {
		t.Fatalf("CONNECTION LOST printed %d times, want 1", n)
	}
	if !r.log.has("! CONNECTION LOST  ssh exited 255  reconnecting in 1 s") {
		t.Fatalf("lines: %v", r.log.lines)
	}
	if n := r.log.count("retrying in 1 s"); n != 1 || r.log.has("retrying in 2 s") {
		t.Fatalf("the batch line names another wait: %v", r.log.lines)
	}
	if r.e.connNote != "ssh exited 255" {
		t.Fatalf("connection note = %q, want the Closed detail", r.e.connNote)
	}
	if _, ok := r.e.synced["a.txt"]; ok {
		t.Fatal("a file of the lost batch was advanced")
	}
}

func TestHeartbeatLineEveryTenSecondsWithoutAConfirmedCount(t *testing.T) {
	r := newRig(t)
	r.srv.block = make(chan struct{})
	r.srv.blockBytes = 2
	done := make(chan struct{})
	go func() {
		r.e.upload(context.Background(), xfer.Plan{}, 4, 1)
		close(done)
	}()
	<-r.srv.entered
	if !r.clk.AwaitWaiters(1, 5*time.Second) {
		t.Fatal("the heartbeat ticker was never armed")
	}
	const line = "still sending: 2 B of 4 B (1 file(s))"
	r.clk.Advance(10 * time.Second)
	waitUntil(t, "first heartbeat line", func() bool { return r.log.count(line) == 1 })
	r.clk.Advance(10 * time.Second)
	waitUntil(t, "second heartbeat line", func() bool { return r.log.count(line) == 2 })
	close(r.srv.block)
	<-done
	r.clk.Advance(30 * time.Second)
	time.Sleep(20 * time.Millisecond)
	if n := r.log.count("still sending"); n != 2 {
		t.Fatalf("%d heartbeat lines, want 2: the ticker kept running after the upload", n)
	}
}

// blockedRun runs the engine with no quiet period and an upload that ends only when the test lets it.
func blockedRun(t *testing.T) (*rig, chan Outcome) {
	t.Helper()
	r := newRig(t)
	r.srv.block = make(chan struct{})
	r.e.batcher.Quiet, r.e.batcher.MaxWait = 0, 0
	r.fs.put("a.txt", 4, 100)
	done := runAsync(r)
	r.e.d.Hub.out <- Event{Path: "a.txt"}
	select {
	case <-r.srv.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the upload never started")
	}
	return r, done
}

func advanceUntilDone(t *testing.T, r *rig, done chan Outcome, step time.Duration) Outcome {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case out := <-done:
			return out
		case <-time.After(5 * time.Millisecond):
			r.clk.Advance(step)
		}
	}
	t.Fatal("the run did not end")
	return Outcome{}
}

func TestStopGivesTheRunningBatchTheGraceThenCancelsIt(t *testing.T) {
	r, done := blockedRun(t)
	r.e.Stop()
	waitUntil(t, "the stopping line", func() bool {
		return r.log.has("stopping: finishing the batch in progress (Ctrl+C again cancels it)")
	})
	out := advanceUntilDone(t, r, done, 10*time.Second)
	if !out.Forced || out.Unconfirmed != 1 {
		t.Fatalf("outcome = %+v, want forced with 1 unconfirmed file", out)
	}
	if !r.log.has("interrupted: 0 of 1 file(s) were confirmed before the stop") {
		t.Fatalf("lines: %v", r.log.lines)
	}
	if !r.log.has(`! 1 change(s) were still waiting and were not sent; run "sftpx up" to send them`) {
		t.Fatalf("no pending line: %v", r.log.lines)
	}
	if r.log.count("stopped: proj") != 1 {
		t.Fatal("no single stopped line")
	}
}

func TestSecondSignalCancelsTheBatchAtOnce(t *testing.T) {
	r, done := blockedRun(t)
	r.e.Stop()
	r.e.Force()
	out := waitOutcome(t, done)
	if !out.Forced || out.Unconfirmed != 1 {
		t.Fatalf("outcome = %+v, want forced with 1 unconfirmed file", out)
	}
	if r.srv.hasFile("a.txt") {
		t.Fatal("a cancelled upload reached the server")
	}
}

func TestBatchThatFinishesInTheGraceIsNotForced(t *testing.T) {
	r, done := blockedRun(t)
	r.e.Stop()
	waitUntil(t, "the stopping line", func() bool { return r.log.has("stopping: finishing the batch in progress") })
	close(r.srv.block)
	out := waitOutcome(t, done)
	if out.Forced || out.Failed || out.Unconfirmed != 0 {
		t.Fatalf("outcome = %+v, want a clean stop", out)
	}
	if !r.srv.hasFile("a.txt") {
		t.Fatal("the batch in progress was not finished")
	}
	if r.log.has("were still waiting") {
		t.Fatalf("a clean stop reports pending changes: %v", r.log.lines)
	}
}

func TestStopCountsChangesThatNeverGotABatch(t *testing.T) {
	r := newRig(t)
	r.e.addEvent(t0, Event{Path: "p.txt"})
	r.e.addEvent(t0, Event{Path: "q.txt"})
	r.e.finish()
	if !r.log.has(`! 2 change(s) were still waiting and were not sent; run "sftpx up" to send them`) {
		t.Fatalf("lines: %v", r.log.lines)
	}
}

func TestFailedStateFileRenameIsRetriedAtTheNextTick(t *testing.T) {
	r := newRig(t)
	target := filepath.Join(r.root, ".sftpx", "lock", "state.json")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	r.e.writeState()
	if !r.e.dirty {
		t.Fatal("a failed write left the state clean")
	}
	if len(r.log.lines) != 0 {
		t.Fatalf("a failed state write was logged: %v", r.log.lines)
	}
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	r.e.housekeeping(r.e.now())
	if r.e.dirty {
		t.Fatal("the next tick did not write the state")
	}
	if _, err := state.ReadWatchState(r.root); err != nil {
		t.Fatal(err)
	}
}

func TestUnstableFileWaitsAndIsAdvancedOnlyWhenItSettles(t *testing.T) {
	r := newRig(t)
	r.fs.put("a.txt", 4, 100)
	for i, size := range []int64{5, 6} {
		r.clk.onSleep = func() { r.fs.put("a.txt", size, float64(101+i)) }
		res := r.batchOnce(t)
		if !res.requeue || r.srv.uploadCount() != 0 {
			t.Fatalf("round %d: requeue %v, uploads %d", i, res.requeue, r.srv.uploadCount())
		}
		if _, ok := r.e.synced["a.txt"]; ok {
			t.Fatalf("round %d: a file that is still changing was advanced", i)
		}
		if r.e.carry != 1 {
			t.Fatalf("round %d: carry = %d, want 1", i, r.e.carry)
		}
	}
	r.clk.onSleep = nil
	res := r.batchOnce(t)
	if res.requeue || !r.srv.hasFile("a.txt") {
		t.Fatalf("the settled file was not sent: requeue %v", res.requeue)
	}
	if sig := r.e.synced["a.txt"]; sig.Size != 6 || sig.Mtime != 102 {
		t.Fatalf("synced = %+v, want the settled 6 B / 102", sig)
	}
	if n := r.log.count("waiting: a.txt is still changing"); n != 1 {
		t.Fatalf("waiting line printed %d times, want once", n)
	}
	if r.e.carry != 0 {
		t.Fatalf("carry = %d after the send", r.e.carry)
	}
}

// What the second stat saw is what counts as sent: a save during the upload is found by the next batch.
func TestSaveDuringTheUploadIsFoundByTheNextBatch(t *testing.T) {
	r := newRig(t)
	r.fs.put("a.txt", 4, 100)
	r.srv.onCheck = func() { r.fs.put("a.txt", 5, 101) }
	r.batchOnce(t)
	r.srv.onCheck = nil
	if sig := r.e.synced["a.txt"]; sig.Size != 4 || sig.Mtime != 100 {
		t.Fatalf("synced = %+v, want the signature that was sent", sig)
	}
	r.batchOnce(t)
	if n := r.srv.uploadCount(); n != 2 {
		t.Fatalf("uploads = %d, want 2", n)
	}
	if f, _ := r.srv.file("a.txt"); f.Size != 5 {
		t.Fatalf("server file = %+v, want the second save", f)
	}
}

func TestChangedFailureIsRetriedAndPrintedOnce(t *testing.T) {
	r := newRig(t)
	r.fs.put("a.txt", 4, 100)
	r.srv.failSend["a.txt"] = xfer.Failure{Path: "a.txt", Kind: "changed", Line: "! CHANGED a.txt  changed while it was sent"}
	for i := 0; i < 3; i++ {
		res := r.batchOnce(t)
		if !res.requeue {
			t.Fatalf("round %d: the batch is not queued again, nothing would retry the file", i)
		}
		if _, ok := r.e.synced["a.txt"]; ok {
			t.Fatalf("round %d: the failed file was advanced", i)
		}
	}
	if n := r.srv.uploadCount(); n != 3 {
		t.Fatalf("uploads = %d, want 3 tries", n)
	}
	if n := r.log.count("! CHANGED a.txt"); n != 1 {
		t.Fatalf("CHANGED line printed %d times, want once", n)
	}
	delete(r.srv.failSend, "a.txt")
	r.batchOnce(t)
	if !r.srv.hasFile("a.txt") || r.e.carry != 0 {
		t.Fatalf("the retry did not send the file (carry %d)", r.e.carry)
	}
}

func TestPermissionFailureIsNotRetriedUntilTheFileChanges(t *testing.T) {
	r := newRig(t)
	r.fs.put("a.txt", 4, 100)
	r.srv.failSend["a.txt"] = xfer.Failure{Path: "a.txt", Kind: "permission", Line: "! PERMISSION a.txt  owner root:root"}
	r.batchOnce(t)
	r.batchOnce(t)
	r.batchOnce(t)
	if n := r.srv.uploadCount(); n != 1 {
		t.Fatalf("uploads = %d, want 1: a permission failure was retried", n)
	}
	if n := r.log.count("! PERMISSION a.txt"); n != 1 {
		t.Fatalf("PERMISSION line printed %d times, want once", n)
	}
	if ws := r.watchState(t); len(ws.Problems) != 1 || ws.Problems[0].Path != "a.txt" || ws.Problems[0].Kind != "permission" {
		t.Fatalf("state problems = %+v", ws.Problems)
	}
	delete(r.srv.failSend, "a.txt")
	r.fs.put("a.txt", 4, 105)
	r.batchOnce(t)
	if n := r.srv.uploadCount(); n != 2 || !r.srv.hasFile("a.txt") {
		t.Fatalf("the changed file was not retried: uploads %d", n)
	}
	if len(r.e.problems) != 0 {
		t.Fatalf("problems = %v after a good send", r.e.problems)
	}
}

func TestSymlinkIsNeverSentOrDeleted(t *testing.T) {
	r := newRig(t)
	r.fs.link("l")
	r.batchOnce(t)
	r.fs.remove("l")
	r.batchOnce(t)
	if n := r.srv.uploadCount(); n != 0 {
		t.Fatalf("uploads = %d for a link that came and went", n)
	}
	r.fs.put("a.txt", 4, 100)
	r.batchOnce(t)
	r.fs.remove("a.txt")
	r.fs.link("a.txt")
	r.batchOnce(t)
	if n := r.srv.uploadCount(); n != 1 {
		t.Fatalf("uploads = %d: a link in place of a synced file was sent or deleted", n)
	}
	if !r.srv.hasFile("a.txt") {
		t.Fatal("the server copy was deleted when a link replaced the file")
	}
	if sig, ok := r.e.synced["a.txt"]; !ok || sig.Type != 'l' {
		t.Fatalf("synced = %+v %v, want the link advanced", sig, ok)
	}
}

func TestSwitchesThroughTheEngine(t *testing.T) {
	t.Run("create off", func(t *testing.T) {
		r := newRig(t)
		r.e.d.Settings.Create = false
		r.fs.put("a.txt", 4, 100)
		r.batchOnce(t)
		if r.srv.uploadCount() != 0 || !r.log.has("skipped create a.txt  (watch.create is off)") {
			t.Fatalf("lines: %v", r.log.lines)
		}
		if _, ok := r.e.synced["a.txt"]; !ok || r.e.carry != 0 {
			t.Fatal("a skipped create was not advanced")
		}
	})
	t.Run("update off", func(t *testing.T) {
		r := newRig(t)
		r.fs.put("a.txt", 4, 100)
		r.batchOnce(t)
		r.e.d.Settings.Update = false
		r.fs.put("a.txt", 5, 101)
		r.batchOnce(t)
		if r.srv.uploadCount() != 1 || !r.log.has("skipped update a.txt  (watch.update is off)") {
			t.Fatalf("lines: %v", r.log.lines)
		}
		if f, _ := r.srv.file("a.txt"); f.Size != 4 {
			t.Fatalf("the server file changed: %+v", f)
		}
		if sig := r.e.synced["a.txt"]; sig.Size != 5 {
			t.Fatalf("synced = %+v, want the skipped state", sig)
		}
	})
	t.Run("delete off", func(t *testing.T) {
		r := newRig(t)
		r.fs.mkdir("d")
		r.fs.put("d/x", 4, 100)
		r.fs.put("a.txt", 4, 100)
		r.batchOnce(t)
		r.e.d.Settings.Delete = false
		r.fs.remove("a.txt")
		r.fs.remove("d/x")
		r.fs.remove("d")
		r.batchOnce(t)
		if r.srv.uploadCount() != 1 || !r.log.has("skipped delete a.txt  (watch.delete is off)") {
			t.Fatalf("lines: %v", r.log.lines)
		}
		if !r.srv.hasFile("a.txt") || !r.srv.hasFile("d/x") || !r.srv.hasDir("d") {
			t.Fatal("something was deleted on the server")
		}
		if _, ok := r.manifest(t).Get("a.txt"); !ok {
			t.Fatal("the manifest lost the record of a skipped delete")
		}
		if _, ok := r.e.synced["a.txt"]; ok || r.e.carry != 0 {
			t.Fatal("a skipped delete was not advanced")
		}
	})
}

func TestFolderRenameUploadsThenDeletesInOnePlan(t *testing.T) {
	r := newRig(t)
	r.fs.mkdir("old")
	r.fs.put("old/f1", 4, 100)
	r.fs.put("old/f2", 4, 100)
	r.batchOnce(t)
	for _, p := range []string{"old/f1", "old/f2", "old"} {
		r.fs.remove(p)
	}
	r.fs.mkdir("new")
	r.fs.put("new/f1", 4, 100)
	r.fs.put("new/f2", 4, 100)
	r.batchOnce(t)
	plan := r.srv.last()
	if !reflect.DeepEqual(itemPaths(plan.Send), []string{"new/f1", "new/f2"}) ||
		!reflect.DeepEqual(itemPaths(plan.Delete), []string{"old/f1", "old/f2"}) {
		t.Fatalf("send %v, delete %v", itemPaths(plan.Send), itemPaths(plan.Delete))
	}
	if !reflect.DeepEqual(plan.Dirs, []string{"new"}) || !reflect.DeepEqual(plan.RmDirs, []string{"old"}) {
		t.Fatalf("dirs %v, rmdirs %v", plan.Dirs, plan.RmDirs)
	}
	if r.srv.hasFile("old/f1") || r.srv.hasDir("old") || !r.srv.hasFile("new/f2") {
		t.Fatal("the server does not hold the renamed folder only")
	}
}

func TestNewEmptyFolderIsCreatedAndARemovedOneIsRemoved(t *testing.T) {
	r := newRig(t)
	r.fs.mkdir("empty")
	r.batchOnce(t)
	if plan := r.srv.last(); !reflect.DeepEqual(plan.Dirs, []string{"empty"}) || len(plan.Send) != 0 {
		t.Fatalf("plan = %+v", plan)
	}
	if !r.srv.hasDir("empty") || !r.log.has("batch 1: update folders") {
		t.Fatalf("lines: %v", r.log.lines)
	}
	r.fs.remove("empty")
	r.batchOnce(t)
	if plan := r.srv.last(); !reflect.DeepEqual(plan.RmDirs, []string{"empty"}) {
		t.Fatalf("plan = %+v", plan)
	}
	if r.srv.hasDir("empty") {
		t.Fatal("the removed folder is still on the server")
	}
}

func TestServerFolderConflictHintNamesRealFix(t *testing.T) {
	r := newRig(t)
	r.srv.setFile("a.txt", xfer.ServerFile{Kind: 'd'})
	r.fs.put("a.txt", 4, 100)
	r.batchOnce(t)
	if !r.log.has(`! CONFLICT a.txt  the server has a folder or link here  see: sftpx diff "a.txt"`) {
		t.Fatalf("lines: %v", r.log.lines)
	}
	if r.log.count(`  hint: remove the server folder or link "a.txt" by hand, then sftpx up -f "a.txt"`) != 1 {
		t.Fatalf("lines: %v", r.log.lines)
	}
	if r.log.count(`  hint: sftpx up -f "a.txt" keeps your local file; sftpx down -f "a.txt" takes the server file`) != 0 {
		t.Fatalf("the up -f hint is printed for a folder conflict: %v", r.log.lines)
	}
}

func TestConflictIsHeldBackUntilItsLineIsCleared(t *testing.T) {
	r := newRig(t)
	r.fs.put("a.txt", 4, 100)
	r.batchOnce(t)
	r.srv.setFile("a.txt", xfer.ServerFile{Kind: 'f', Size: 9, Mtime: 300})
	r.fs.put("a.txt", 5, 200)
	r.batchOnce(t)
	if !r.log.has(`! CONFLICT a.txt  server changed since last sync  see: sftpx diff "a.txt"`) {
		t.Fatalf("lines: %v", r.log.lines)
	}
	hint := `  hint: sftpx up -f "a.txt" keeps your local file; sftpx down -f "a.txt" takes the server file`
	if r.log.count(hint) != 1 {
		t.Fatalf("hint line printed %d times, want once", r.log.count(hint))
	}
	if got := state.ListConflicts(r.root); !reflect.DeepEqual(got, []string{"a.txt"}) {
		t.Fatalf("conflicts = %v", got)
	}
	if r.srv.uploadCount() != 1 {
		t.Fatal("a conflicting file was sent")
	}

	r.fs.put("a.txt", 6, 210)
	r.batchOnce(t)
	if r.srv.uploadCount() != 1 || !r.log.has("held back: 1 file(s) with an open conflict (sftpx status lists them)") {
		t.Fatalf("the second save was not held back: %v", r.log.lines)
	}
	if ws := r.watchState(t); ws.Conflicts != 1 || ws.Pending != 0 || !ws.Idle {
		t.Fatalf("state = conflicts %d, pending %d, idle %v: an open conflict must not keep the watch busy", ws.Conflicts, ws.Pending, ws.Idle)
	}

	man := r.manifest(t)
	man.Set("a.txt", state.Rec{Size: 6, Mtime: 210})
	if err := man.Save(r.root); err != nil {
		t.Fatal(err)
	}
	r.srv.setFile("a.txt", xfer.ServerFile{Kind: 'f', Size: 6, Mtime: 210})
	if err := state.ClearConflicts(r.root, []string{"a.txt"}); err != nil {
		t.Fatal(err)
	}
	r.fs.put("a.txt", 7, 220)
	r.batchOnce(t)
	if f, _ := r.srv.file("a.txt"); f.Size != 7 || r.srv.uploadCount() != 2 {
		t.Fatalf("the path is not back in auto-sync: server %+v, uploads %d", f, r.srv.uploadCount())
	}
}

func TestOtherConflictRowsThroughTheEngine(t *testing.T) {
	t.Run("never synced and different", func(t *testing.T) {
		r := newRig(t)
		r.srv.setFile("n.txt", xfer.ServerFile{Kind: 'f', Size: 3, Mtime: 50})
		r.fs.put("n.txt", 4, 100)
		r.batchOnce(t)
		if !r.log.has(`! CONFLICT n.txt  the server has a different file that was never synced  see: sftpx diff "n.txt"`) || r.srv.uploadCount() != 0 {
			t.Fatalf("lines: %v", r.log.lines)
		}
	})
	t.Run("delete of a changed server file", func(t *testing.T) {
		r := newRig(t)
		r.fs.put("a.txt", 4, 100)
		r.batchOnce(t)
		r.srv.setFile("a.txt", xfer.ServerFile{Kind: 'f', Size: 9, Mtime: 300})
		r.fs.remove("a.txt")
		r.batchOnce(t)
		if !r.log.has(`! CONFLICT a.txt  server changed since last sync (delete not sent)  see: sftpx diff "a.txt"`) {
			t.Fatalf("lines: %v", r.log.lines)
		}
		if f, ok := r.srv.file("a.txt"); !ok || f.Size != 9 || r.srv.uploadCount() != 1 {
			t.Fatal("the changed server file was deleted")
		}
	})
	t.Run("server file gone is sent again", func(t *testing.T) {
		r := newRig(t)
		r.fs.put("a.txt", 4, 100)
		r.batchOnce(t)
		r.srv.dropFile("a.txt")
		r.fs.put("a.txt", 5, 101)
		r.batchOnce(t)
		if f, ok := r.srv.file("a.txt"); !ok || f.Size != 5 {
			t.Fatalf("server file = %+v %v", f, ok)
		}
	})
}

func TestStateFileAfterASend(t *testing.T) {
	r := newRig(t)
	r.fs.put("a.txt", 4, 100)
	r.batchOnce(t)
	ws := r.watchState(t)
	if ws.SentFiles != 1 || ws.LastSyncFiles != 1 || ws.LastSync != t0.Format(time.RFC3339) {
		t.Fatalf("state = %+v", ws)
	}
	if ws.Connection != "connected" || ws.Pending != 0 || !ws.Idle || ws.Problems == nil || len(ws.Problems) != 0 {
		t.Fatalf("state = %+v", ws)
	}
	if ws.PID != 1 || ws.Mode != "poll" || ws.Started != t0.Format(time.RFC3339) {
		t.Fatalf("state = %+v", ws)
	}
}
