package watch

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"sftpx/internal/state"
	"sftpx/internal/xfer"
)

func (s *fakeServer) dropFile(p string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.files, p)
}

func (s *fakeServer) file(p string) (xfer.ServerFile, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.files[p]
	return f, ok
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out: %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// heldRig syncs a.txt, b.txt and c.txt, then deletes them all locally with deleteMax 2: the three deletes are
// held for a question.
func heldRig(t *testing.T) *rig {
	t.Helper()
	r := newRig(t)
	r.e.d.Settings.DeleteMax = 2
	names := []string{"a.txt", "b.txt", "c.txt"}
	for _, p := range names {
		r.fs.put(p, 4, 100)
	}
	r.batchOnce(t)
	for _, p := range names {
		r.fs.remove(p)
	}
	r.batchOnce(t)
	if n := len(r.e.waiting); n != 3 {
		t.Fatalf("held deletes = %d, want 3", n)
	}
	if n := r.srv.uploadCount(); n != 1 {
		t.Fatalf("uploads = %d, want 1: a delete went out before the answer", n)
	}
	return r
}

// openQuestion starts the question with an asker that stays open until reply is called.
func (r *rig) openQuestion(t *testing.T) {
	t.Helper()
	r.ask.mu.Lock()
	r.ask.hold = make(chan Answer)
	want := r.ask.calls + 1
	r.ask.mu.Unlock()
	r.e.maybeAsk(t.Context())
	waitUntil(t, "the asker is called", func() bool { return r.ask.callCount() >= want })
}

// reply answers the open question and lets the engine take the answer.
func (r *rig) reply(t *testing.T, ans Answer) {
	t.Helper()
	r.ask.hold <- ans
	select {
	case msg := <-r.e.answers:
		r.e.answered(r.e.now(), msg)
	case <-time.After(5 * time.Second):
		t.Fatal("the question was never answered")
	}
}

func (r *rig) watchState(t *testing.T) state.WatchState {
	t.Helper()
	r.e.writeState()
	ws, err := state.ReadWatchState(r.root)
	if err != nil {
		t.Fatal(err)
	}
	return ws
}

// Without a window nothing is deleted and the line names the command that deletes (SPEC 10.7, 7.6).
func TestNoDesktopHoldsDeletesAndDeletesNothing(t *testing.T) {
	r := newRig(t)
	r.e.d.Settings.DeleteMax = 1
	r.fs.put("a.txt", 4, 100)
	r.fs.put("b.txt", 4, 100)
	r.batchOnce(t)
	r.fs.remove("a.txt")
	r.fs.remove("b.txt")
	r.batchOnce(t)
	r.ask.err = ErrNoDesktop
	r.answer(t, No)
	r.runJobs(t)
	if !r.srv.hasFile("a.txt") || !r.srv.hasFile("b.txt") {
		t.Fatal("a delete was sent without a window")
	}
	if !r.log.has("! DELETES HELD: 2 file(s) were deleted here but are still on srv:/x") {
		t.Fatal("no DELETES HELD line")
	}
	if !r.log.has("sftpx up --delete") {
		t.Fatal("the DELETES HELD line does not name the command")
	}
	if len(r.e.waiting) != 0 || r.e.asking {
		t.Fatal("held deletes still wait after the no-desktop report")
	}
}

// Exactly deleteMax deletes of one batch go into that batch with no question; one more is held.
func TestDeletesAtDeleteMaxGoWithoutAQuestion(t *testing.T) {
	r := newRig(t)
	r.e.d.Settings.DeleteMax = 2
	names := []string{"a.txt", "b.txt", "c.txt", "d.txt", "e.txt"}
	for _, p := range names {
		r.fs.put(p, 4, 100)
	}
	r.batchOnce(t)
	r.fs.remove("a.txt")
	r.fs.remove("b.txt")
	r.batchOnce(t)
	if n := r.srv.uploadCount(); n != 2 {
		t.Fatalf("uploads = %d, want 2", n)
	}
	if got := len(r.srv.last().Delete); got != 2 {
		t.Fatalf("deletes in the batch = %d, want 2", got)
	}
	if len(r.e.waiting) != 0 || r.ask.calls != 0 {
		t.Fatal("a question was asked at deleteMax")
	}
	if strings.Contains(r.log.lines[len(r.log.lines)-1], "delete question") {
		t.Fatal("the last line is a question")
	}

	r.fs.remove("c.txt")
	r.fs.remove("d.txt")
	r.fs.remove("e.txt")
	r.fs.put("new.txt", 4, 100)
	r.batchOnce(t)
	if len(r.srv.last().Delete) != 0 || !r.srv.hasFile("c.txt") || !r.srv.hasFile("d.txt") || !r.srv.hasFile("e.txt") {
		t.Fatal("one more than deleteMax was sent instead of held")
	}
	if !r.srv.hasFile("new.txt") {
		t.Fatal("the upload of the same batch was held back with the deletes")
	}
	if len(r.e.waiting) != 3 {
		t.Fatalf("held = %d, want 3 (all deletes of the batch)", len(r.e.waiting))
	}
	r.e.maybeAsk(t.Context())
	if !r.log.has("delete question: 3 file(s) on srv:/x wait for an answer") {
		t.Fatal("no question line for the held deletes")
	}
}

func TestDeleteMaxBoundaryTwentyGoTwentyOneAreHeld(t *testing.T) {
	for _, n := range []int{20, 21} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			r := newRig(t)
			for i := 0; i < n; i++ {
				r.fs.put(fmt.Sprintf("f%02d.txt", i), 1, 100)
			}
			r.batchOnce(t)
			for i := 0; i < n; i++ {
				r.fs.remove(fmt.Sprintf("f%02d.txt", i))
			}
			r.fs.put("new.txt", 1, 100)
			r.batchOnce(t)
			deletes := len(r.srv.last().Delete)
			if n == 20 && (deletes != 20 || len(r.e.waiting) != 0) {
				t.Fatalf("20 deletes: sent %d, held %d, want 20 and 0", deletes, len(r.e.waiting))
			}
			if n == 21 && (deletes != 0 || len(r.e.waiting) != 21) {
				t.Fatalf("21 deletes: sent %d, held %d, want 0 and 21", deletes, len(r.e.waiting))
			}
			if !r.srv.hasFile("new.txt") {
				t.Fatal("the upload of the same batch did not go")
			}
		})
	}
}

// Yes after the server file changed while the question was open: that path is a conflict, the others go.
func TestYesAfterServerFileChangedIsAConflictNotADelete(t *testing.T) {
	r := heldRig(t)
	r.srv.setFile("b.txt", xfer.ServerFile{Kind: 'f', Size: 99, Mtime: 500})
	r.answer(t, Yes)
	r.runJobs(t)
	if r.srv.hasFile("a.txt") || r.srv.hasFile("c.txt") {
		t.Fatal("the unchanged files were not deleted")
	}
	if f, ok := r.srv.file("b.txt"); !ok || f.Size != 99 {
		t.Fatalf("the changed server file was touched: %+v %v", f, ok)
	}
	if !r.log.has("! CONFLICT b.txt  server changed since last sync (delete not sent)  see: sftpx diff \"b.txt\"") {
		t.Fatalf("no conflict line: %v", r.log.lines)
	}
	if got := state.ListConflicts(r.root); !reflect.DeepEqual(got, []string{"b.txt"}) {
		t.Fatalf("conflicts = %v", got)
	}
	if !r.log.has("deletes confirmed: 2 file(s) (1 dropped: 1 conflict, 0 already gone, 0 back on disk)") {
		t.Fatalf("no confirmation line with the dropped count: %v", r.log.lines)
	}
	if len(r.e.waiting) != 0 {
		t.Fatal("a conflict path went back into the question")
	}
}

// Yes with a path that exists locally again: the delete guard drops it.
func TestYesWithAPathBackOnDiskDropsIt(t *testing.T) {
	r := heldRig(t)
	r.fs.put("c.txt", 4, 100)
	r.answer(t, Yes)
	r.runJobs(t)
	if !r.srv.hasFile("c.txt") {
		t.Fatal("a file that is back on disk was deleted on the server")
	}
	if r.srv.hasFile("a.txt") || r.srv.hasFile("b.txt") {
		t.Fatal("the other held deletes were not sent")
	}
	if !r.log.has("deletes confirmed: 2 file(s) (1 dropped: 0 conflict, 0 already gone, 1 back on disk)") {
		t.Fatalf("lines: %v", r.log.lines)
	}
	if got := r.srv.last().Delete; len(got) != 2 {
		t.Fatalf("delete plan = %v, want 2 items", got)
	}
}

// Yes with a path whose server file is already gone: only the manifest record goes.
func TestYesWithServerFileAlreadyGoneRemovesOnlyTheRecord(t *testing.T) {
	r := heldRig(t)
	r.srv.dropFile("a.txt")
	r.answer(t, Yes)
	r.runJobs(t)
	if _, ok := r.manifest(t).Get("a.txt"); ok {
		t.Fatal("the manifest still has a record of a.txt")
	}
	for _, it := range r.srv.last().Delete {
		if it.Path == "a.txt" {
			t.Fatal("a delete was sent for a file the server no longer has")
		}
	}
	if !r.log.has("deletes confirmed: 2 file(s) (1 dropped: 0 conflict, 1 already gone, 0 back on disk)") {
		t.Fatalf("lines: %v", r.log.lines)
	}
}

// A path with an open conflict is dropped from the delete run before the server is asked.
func TestYesWithAnOpenConflictDropsThePath(t *testing.T) {
	r := heldRig(t)
	if err := state.AddConflict(r.root, "a.txt", r.e.now()); err != nil {
		t.Fatal(err)
	}
	r.answer(t, Yes)
	r.runJobs(t)
	if !r.srv.hasFile("a.txt") {
		t.Fatal("a path with an open conflict was deleted")
	}
	if r.srv.hasFile("b.txt") || r.srv.hasFile("c.txt") {
		t.Fatal("the other held deletes were not sent")
	}
	if !r.log.has("(1 dropped: 1 conflict, 0 already gone, 0 back on disk)") {
		t.Fatalf("lines: %v", r.log.lines)
	}
}

// Yes with a failed fresh Check: nothing is deleted and the paths wait for the next question.
func TestYesWithFailedFreshCheckPutsThePathsBack(t *testing.T) {
	for name, set := range map[string]func(*fakeServer){
		"error": func(s *fakeServer) { s.checkErr = errors.New("ssh exited 255") },
		"lost":  func(s *fakeServer) { s.checkLost = true },
	} {
		t.Run(name, func(t *testing.T) {
			r := heldRig(t)
			set(r.srv)
			r.answer(t, Yes)
			r.runJobs(t)
			for _, p := range []string{"a.txt", "b.txt", "c.txt"} {
				if !r.srv.hasFile(p) {
					t.Fatalf("%s was deleted although the check failed", p)
				}
			}
			if len(r.e.waiting) != 3 {
				t.Fatalf("waiting = %d, want 3: the paths did not go back into the question", len(r.e.waiting))
			}
			if r.e.connection != "reconnecting" {
				t.Fatalf("connection = %q after a failed check", r.e.connection)
			}
			if !r.log.has("! DELETES FAILED: connection lost while checking the server; retrying in 1 s") {
				t.Fatalf("lines: %v", r.log.lines)
			}
			if r.ask.calls != 1 {
				t.Fatalf("asked %d times before the retry time", r.ask.calls)
			}
			r.e.maybeAsk(t.Context())
			if r.e.asking {
				t.Fatal("the question opened again before the retry time")
			}
		})
	}
}

// No: the paths stay on the server, nothing asks again, and a path that is deleted again is a new question.
func TestNoIsNotAskedAgainButANewDeleteIs(t *testing.T) {
	r := heldRig(t)
	r.answer(t, No)
	r.runJobs(t)
	if !r.log.has(`deletes refused: 3 file(s) stay on the server (sftpx diff shows them as "only remote")`) {
		t.Fatalf("lines: %v", r.log.lines)
	}
	for _, p := range []string{"a.txt", "b.txt", "c.txt"} {
		if !r.srv.hasFile(p) {
			t.Fatalf("%s was deleted after No", p)
		}
	}
	r.fs.put("other.txt", 1, 100)
	r.batchOnce(t)
	r.batchOnce(t)
	r.e.maybeAsk(t.Context())
	if r.ask.calls != 1 || r.e.asking || len(r.e.waiting) != 0 {
		t.Fatalf("asked %d times, asking %v, waiting %d: a refused delete came back", r.ask.calls, r.e.asking, len(r.e.waiting))
	}

	for _, p := range []string{"a.txt", "b.txt", "c.txt"} {
		r.fs.put(p, 4, 100)
	}
	r.batchOnce(t)
	for _, p := range []string{"a.txt", "b.txt", "c.txt"} {
		r.fs.remove(p)
	}
	r.batchOnce(t)
	r.answer(t, No)
	if r.ask.calls != 2 {
		t.Fatalf("asked %d times, want 2: the second delete was not asked", r.ask.calls)
	}
	if want := []string{"a.txt", "b.txt", "c.txt"}; !reflect.DeepEqual(r.ask.sets[1], want) {
		t.Fatalf("second question = %v", r.ask.sets[1])
	}
}

// A Hold while a question is open waits and joins the next question; uploads go on in the meantime.
func TestSecondHoldJoinsTheNextQuestionAndUploadsContinue(t *testing.T) {
	r := newRig(t)
	r.e.d.Settings.DeleteMax = 2
	first := []string{"a.txt", "b.txt", "c.txt"}
	second := []string{"d.txt", "e.txt", "f.txt"}
	for _, p := range append(append([]string{}, first...), second...) {
		r.fs.put(p, 4, 100)
	}
	r.batchOnce(t)
	for _, p := range first {
		r.fs.remove(p)
	}
	r.batchOnce(t)
	r.openQuestion(t)
	if ws := r.watchState(t); ws.HeldDeletes != 3 {
		t.Fatalf("heldDeletes with the question open = %d, want 3", ws.HeldDeletes)
	}

	r.fs.put("new.txt", 5, 100)
	r.batchOnce(t)
	if !r.srv.hasFile("new.txt") {
		t.Fatal("an upload did not go while the question was open")
	}
	if !r.e.asking {
		t.Fatal("the question closed on its own")
	}

	for _, p := range second {
		r.fs.remove(p)
	}
	r.batchOnce(t)
	r.e.maybeAsk(t.Context())
	if r.ask.callCount() != 1 {
		t.Fatalf("a second question opened while the first was open (%d calls)", r.ask.callCount())
	}
	if ws := r.watchState(t); ws.HeldDeletes != 6 {
		t.Fatalf("heldDeletes = %d, want 6 (open question plus waiting set)", ws.HeldDeletes)
	}

	r.reply(t, No)
	r.openQuestion(t)
	if !reflect.DeepEqual(r.ask.sets[1], second) {
		t.Fatalf("second question = %v, want %v", r.ask.sets[1], second)
	}
	r.reply(t, No)
	if ws := r.watchState(t); ws.HeldDeletes != 0 {
		t.Fatalf("heldDeletes after the answers = %d, want 0", ws.HeldDeletes)
	}
}

func TestHeldDeletesInStateFile(t *testing.T) {
	t.Run("open question then no", func(t *testing.T) {
		r := heldRig(t)
		if ws := r.watchState(t); ws.HeldDeletes != 3 || ws.Idle != true {
			t.Fatalf("before the question: heldDeletes %d idle %v", ws.HeldDeletes, ws.Idle)
		}
		r.openQuestion(t)
		if ws := r.watchState(t); ws.HeldDeletes != 3 {
			t.Fatalf("question open: heldDeletes = %d, want 3", ws.HeldDeletes)
		}
		r.reply(t, No)
		if ws := r.watchState(t); ws.HeldDeletes != 0 {
			t.Fatalf("after No: heldDeletes = %d, want 0", ws.HeldDeletes)
		}
	})
	t.Run("no desktop", func(t *testing.T) {
		r := heldRig(t)
		r.ask.err = ErrNoDesktop
		r.answer(t, No)
		if ws := r.watchState(t); ws.HeldDeletes != 0 {
			t.Fatalf("after ErrNoDesktop: heldDeletes = %d, want 0", ws.HeldDeletes)
		}
	})
}
