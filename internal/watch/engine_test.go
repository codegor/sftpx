package watch

import (
	"context"
	"errors"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"sftpx/internal/clock"
	"sftpx/internal/ignore"
	"sftpx/internal/scan"
	"sftpx/internal/state"
	"sftpx/internal/xfer"
)

type fakeFS struct {
	mu      sync.Mutex
	entries map[string]scan.Entry
	fold    bool // Stat finds a path under any letter case, like lstat on NTFS
	strict  bool // Stat fails with ENOTDIR below a path that is a file, like lstat on Linux
	scanErr error
}

func (f *fakeFS) put(p string, size int64, mtime float64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.entries[p] = scan.Entry{Path: p, Type: 'f', Size: size, Mtime: mtime}
}

func (f *fakeFS) mkdir(p string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.entries[p] = scan.Entry{Path: p, Type: 'd'}
}

func (f *fakeFS) link(p string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.entries[p] = scan.Entry{Path: p, Type: 'l'}
}

func (f *fakeFS) remove(p string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.entries, p)
}

func (f *fakeFS) Scan() ([]scan.Entry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.scanErr != nil {
		return nil, f.scanErr
	}
	out := make([]scan.Entry, 0, len(f.entries))
	for _, en := range f.entries {
		out = append(out, en)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

func (f *fakeFS) Stat(p string) (scan.Entry, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.strict {
		for parent := path.Dir(p); parent != "."; parent = path.Dir(parent) {
			if en, ok := f.entries[parent]; ok && en.Type != 'd' {
				return scan.Entry{}, false, &fs.PathError{Op: "lstat", Path: p, Err: syscall.ENOTDIR}
			}
		}
	}
	if f.fold {
		for k, en := range f.entries {
			if strings.EqualFold(k, p) {
				en.Path = p
				return en, true, nil
			}
		}
	}
	en, ok := f.entries[p]
	return en, ok, nil
}

// fakeServer keeps what the server holds. Uploads apply like the real script: the server stores the whole
// second of each mtime, and a delete listed in failDelete is refused.
type fakeServer struct {
	mu         sync.Mutex
	files      map[string]xfer.ServerFile
	dirs       map[string]bool
	uploads    []xfer.Plan
	uploadErr  error
	lostNext   bool
	failDelete map[string]xfer.Failure
	failSend   map[string]xfer.Failure
	closed     chan error
	checkErr   error
	checkLost  bool
	checks     int
	onCheck    func()
	// block, when set, holds every upload until it is closed or the upload is cancelled (Interrupted).
	block      chan struct{}
	blockBytes int64
	entered    chan struct{}
}

func (s *fakeServer) Check(_ context.Context, paths []string) (xfer.CheckResult, error) {
	if s.onCheck != nil {
		s.onCheck()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.checks++
	if s.checkErr != nil {
		return xfer.CheckResult{}, s.checkErr
	}
	if s.checkLost {
		return xfer.CheckResult{Lost: true}, nil
	}
	res := xfer.CheckResult{Files: map[string]xfer.ServerFile{}}
	for _, p := range paths {
		if f, ok := s.files[p]; ok {
			res.Files[p] = f
		}
	}
	return res, nil
}

func (s *fakeServer) Upload(ctx context.Context, p xfer.Plan, h xfer.Hooks) (xfer.Result, error) {
	if s.block != nil {
		if h.OnBytes != nil && s.blockBytes > 0 {
			h.OnBytes(s.blockBytes)
		}
		select {
		case s.entered <- struct{}{}:
		default:
		}
		select {
		case <-s.block:
		case <-ctx.Done():
			s.mu.Lock()
			s.uploads = append(s.uploads, p)
			s.mu.Unlock()
			return xfer.Result{Interrupted: true}, nil
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.uploads = append(s.uploads, p)
	if s.uploadErr != nil {
		return xfer.Result{}, s.uploadErr
	}
	var res xfer.Result
	if s.lostNext {
		s.lostNext = false
		res.Lost = true
		return res, nil
	}
	for _, d := range p.Dirs {
		s.dirs[d] = true
	}
	for _, it := range p.Send {
		if f, bad := s.failSend[it.Path]; bad {
			res.Failed = append(res.Failed, f)
			if h.OnProblem != nil {
				h.OnProblem(f)
			}
			continue
		}
		mt := math.Floor(it.Mtime)
		s.files[it.Path] = xfer.ServerFile{Kind: 'f', Size: it.Size, Mtime: mt}
		res.Sent = append(res.Sent, xfer.Done{Path: it.Path, Size: it.Size, Mtime: mt})
		if h.OnFile != nil {
			h.OnFile(it.Path, it.Size)
		}
	}
	for _, it := range p.Delete {
		if f, bad := s.failDelete[it.Path]; bad {
			res.Failed = append(res.Failed, f)
			if h.OnProblem != nil {
				h.OnProblem(f)
			}
			continue
		}
		delete(s.files, it.Path)
		res.Deleted = append(res.Deleted, it.Path)
	}
	for _, d := range p.RmDirs {
		delete(s.dirs, d)
	}
	return res, nil
}

func (s *fakeServer) Redial(context.Context) error { return nil }

func (s *fakeServer) Connected() bool { return true }

func (s *fakeServer) Closed() <-chan error { return s.closed }

func (s *fakeServer) Describe() string { return "srv:/x" }

func (s *fakeServer) User() string { return "alex" }

func (s *fakeServer) ServerPID() int { return 1 }

func (s *fakeServer) uploadCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.uploads)
}

func (s *fakeServer) last() xfer.Plan {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.uploads[len(s.uploads)-1]
}

func (s *fakeServer) hasFile(p string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.files[p]
	return ok
}

func (s *fakeServer) hasDir(p string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dirs[p]
}

func (s *fakeServer) setFile(p string, f xfer.ServerFile) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.files[p] = f
}

type fakeLog struct {
	mu    sync.Mutex
	lines []string
}

func (l *fakeLog) add(text string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, text)
}

func (l *fakeLog) Info(text string) {
	l.add(text)
}

func (l *fakeLog) Problem(text string) {
	l.add(text)
}

func (l *fakeLog) Detail(text string) {
	l.add(text)
}

// count is the number of lines that contain sub.
func (l *fakeLog) count(sub string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, line := range l.lines {
		if strings.Contains(line, sub) {
			n++
		}
	}
	return n
}

func (l *fakeLog) has(sub string) bool { return l.count(sub) > 0 }

type fakeAsker struct {
	mu    sync.Mutex
	ans   Answer
	err   error
	calls int
	sets  [][]string
	// hold, when set, keeps the question open until a value is sent on it.
	hold chan Answer
}

func (a *fakeAsker) ConfirmDeletes(ctx context.Context, _, _ string, paths []string) (Answer, error) {
	a.mu.Lock()
	a.calls++
	a.sets = append(a.sets, append([]string(nil), paths...))
	ans, err, hold := a.ans, a.err, a.hold
	a.mu.Unlock()
	if hold != nil {
		select {
		case ans = <-hold:
		case <-ctx.Done():
			return No, ctx.Err()
		}
	}
	return ans, err
}

func (a *fakeAsker) callCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.calls
}

// testClock never waits: Sleep runs onSleep and returns at once. Timers and tickers are the fake ones.
type testClock struct {
	*clock.Fake
	onSleep func()
}

func (c *testClock) Sleep(ctx context.Context, _ time.Duration) error {
	if c.onSleep != nil {
		c.onSleep()
	}
	return ctx.Err()
}

func newFakeServer() *fakeServer {
	return &fakeServer{files: map[string]xfer.ServerFile{}, dirs: map[string]bool{}, failDelete: map[string]xfer.Failure{},
		failSend: map[string]xfer.Failure{}, closed: make(chan error, 4), entered: make(chan struct{}, 8)}
}

type rig struct {
	e    *Engine
	fs   *fakeFS
	srv  *fakeServer
	log  *fakeLog
	clk  *testClock
	ask  *fakeAsker
	root string
	n    int
}

func testSettings() Settings {
	return Settings{
		Quiet: 2 * time.Second, MaxWait: 10 * time.Second, StableGap: 300 * time.Millisecond,
		Heartbeat: 10 * time.Second, Retry: []time.Duration{time.Second, 2 * time.Second, 5 * time.Second},
		StopGrace: 10 * time.Second, Housekeeping: 500 * time.Millisecond, DeleteMax: 20,
		Create: true, Update: true, Delete: true, TolSec: 2, FileMode: "0644", DirMode: "0755", MaxCheck: 20000,
	}
}

func newRig(t *testing.T) *rig {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".sftpx", "lock"), 0o755); err != nil {
		t.Fatal(err)
	}
	r := &rig{
		fs:   &fakeFS{entries: map[string]scan.Entry{}},
		srv:  newFakeServer(),
		log:  &fakeLog{},
		clk:  &testClock{Fake: clock.NewFake(t0)},
		ask:  &fakeAsker{},
		root: root,
	}
	d := Deps{Clock: r.clk, FS: r.fs, Hub: NewHub(newScriptSource()), Server: r.srv, Log: r.log, Asker: r.ask,
		Notify: NoopNotifier{}, Policy: StopPolicy{}, Root: root, Project: "proj", Remote: "srv:/x",
		Settings: testSettings(), PID: 1, Mode: "poll"}
	r.e = NewEngine(d)
	r.e.started = t0
	return r
}

// batchOnce runs one batch as Run does: the job on a worker, then its result applied.
func (r *rig) batchOnce(t *testing.T) jobResult {
	t.Helper()
	r.n++
	res := r.e.batch(context.Background(), job{kind: "batch", n: r.n, mem: r.e.copyMem()})
	r.e.applyBatch(r.e.now(), res)
	return res
}

// answer opens the delete question and gives it the answer, as the asker goroutine would.
func (r *rig) answer(t *testing.T, ans Answer) {
	t.Helper()
	r.ask.mu.Lock()
	r.ask.ans = ans
	r.ask.mu.Unlock()
	r.e.maybeAsk(context.Background())
	if !r.e.asking {
		t.Fatal("no delete question is open")
	}
	select {
	case msg := <-r.e.answers:
		r.e.answered(r.e.now(), msg)
	case <-time.After(5 * time.Second):
		t.Fatal("the question was never answered")
	}
}

// runJobs runs the delete jobs that answered Yes, as the engine loop does.
func (r *rig) runJobs(t *testing.T) {
	t.Helper()
	for len(r.e.jobs) > 0 {
		j := r.e.jobs[0]
		r.e.jobs = r.e.jobs[1:]
		r.e.applyDelete(r.e.now(), r.e.deleteRun(context.Background(), j))
	}
}

func (r *rig) manifest(t *testing.T) *state.Manifest {
	t.Helper()
	man, err := state.LoadManifest(r.root)
	if err != nil {
		t.Fatal(err)
	}
	return man
}

func TestSecondSaveWithSameSizeWithinToleranceIsSent(t *testing.T) {
	r := newRig(t)
	r.fs.put("a.txt", 4, 100.5)
	r.batchOnce(t)
	if !r.srv.hasFile("a.txt") || r.srv.uploadCount() != 1 {
		t.Fatal("the first version was not sent")
	}
	r.fs.put("a.txt", 4, 101.3)
	r.batchOnce(t)
	if n := r.srv.uploadCount(); n != 2 {
		t.Fatalf("uploads = %d, want 2: the second save was taken for an echo", n)
	}
	if r.log.has("already on the server") {
		t.Fatal("the second save was reported as already on the server")
	}
}

func TestDownWrittenFileIsEchoedNotSent(t *testing.T) {
	r := newRig(t)
	r.srv.setFile("a.txt", xfer.ServerFile{Kind: 'f', Size: 4, Mtime: 200})
	r.fs.put("a.txt", 4, 200)
	r.batchOnce(t)
	if n := r.srv.uploadCount(); n != 0 {
		t.Fatalf("uploads = %d, want 0", n)
	}
	if !r.log.has("already on the server: 1 file(s), not sent again") {
		t.Fatal("no echo line")
	}
	if rec, ok := r.manifest(t).Get("a.txt"); !ok || rec.Mtime != 200 {
		t.Fatalf("manifest after echo = %+v %v", rec, ok)
	}
}

func TestDeleteFailureIsReportedOnceAndAdvanced(t *testing.T) {
	r := newRig(t)
	r.fs.put("a.txt", 4, 100)
	r.batchOnce(t)
	r.fs.remove("a.txt")
	r.srv.failDelete["a.txt"] = xfer.Failure{Path: "a.txt", Kind: "permission", Line: "! PERMISSION a.txt  cannot delete"}
	res := r.batchOnce(t)
	if res.failed {
		t.Fatalf("batch failed: %s", res.reason)
	}
	if _, pending := r.e.synced["a.txt"]; pending {
		t.Fatal("a refused delete is still pending")
	}
	if r.e.carry != 0 || r.e.batcher.Pending() != 0 {
		t.Fatalf("carry = %d, pending = %d after a refused delete", r.e.carry, r.e.batcher.Pending())
	}
	for i := 0; i < 3; i++ {
		r.batchOnce(t)
	}
	if n := r.srv.uploadCount(); n != 2 {
		t.Fatalf("uploads = %d, want 2: the refused delete was tried again", n)
	}
	if n := r.log.count("! PERMISSION a.txt"); n != 1 {
		t.Fatalf("PERMISSION line printed %d times, want once", n)
	}
}

func TestRefusedDeleteFailureIsNotAskedAgain(t *testing.T) {
	r := newRig(t)
	r.e.d.Settings.DeleteMax = 1
	r.fs.put("a.txt", 4, 100)
	r.fs.put("b.txt", 4, 100)
	r.batchOnce(t)
	r.fs.remove("a.txt")
	r.fs.remove("b.txt")
	r.srv.failDelete["a.txt"] = xfer.Failure{Path: "a.txt", Kind: "permission", Line: "! PERMISSION a.txt  cannot delete"}
	r.batchOnce(t)
	r.answer(t, Yes)
	r.runJobs(t)
	if r.srv.hasFile("b.txt") {
		t.Fatal("b.txt was not deleted")
	}
	if len(r.e.waiting) != 0 {
		t.Fatalf("refused delete went back to the question: %v", r.e.waiting)
	}
	if _, ok := r.e.problems["a.txt"]; !ok {
		t.Fatal("refused delete not stored as a problem")
	}
}

func TestHeldFolderIsRemovedWithTheDeleteAnswer(t *testing.T) {
	r := newRig(t)
	r.e.d.Settings.DeleteMax = 2
	r.fs.mkdir("d")
	for _, p := range []string{"d/1", "d/2", "d/3"} {
		r.fs.put(p, 1, 100)
	}
	r.batchOnce(t)
	if !r.srv.hasDir("d") {
		t.Fatal("folder d was not created on the server")
	}
	r.fs.remove("d/1")
	r.fs.remove("d/2")
	r.fs.remove("d/3")
	r.fs.remove("d")
	r.batchOnce(t)
	if n := r.srv.uploadCount(); n != 1 {
		t.Fatalf("uploads = %d, want 1: the held batch sent deletes or folder removals", n)
	}
	r.answer(t, Yes)
	r.runJobs(t)
	if r.srv.hasFile("d/1") || r.srv.hasFile("d/2") || r.srv.hasFile("d/3") {
		t.Fatal("held files were not deleted")
	}
	if r.srv.hasDir("d") {
		t.Fatal("the emptied server folder d was not removed")
	}
	if !r.log.has("deletes confirmed: 3 file(s)") {
		t.Fatal("no confirmation line")
	}
}

func TestFailedBatchDoesNotAdvanceFolders(t *testing.T) {
	r := newRig(t)
	r.fs.mkdir("new")
	r.fs.put("x.txt", 1, 100)
	r.srv.uploadErr = errors.New("connection reset by peer")
	res := r.batchOnce(t)
	if !res.failed {
		t.Fatal("the batch should have failed")
	}
	if _, ok := r.e.synced["new"]; ok {
		t.Fatal("folder of a failed batch was advanced")
	}
	if _, ok := r.e.synced["x.txt"]; ok {
		t.Fatal("file of a failed batch was advanced")
	}
	r.srv.uploadErr = nil
	r.batchOnce(t)
	if !containsStr(r.srv.last().Dirs, "new") {
		t.Fatalf("the retried batch does not create folder new: dirs %v", r.srv.last().Dirs)
	}
}

func TestLostConnectionCountedOnce(t *testing.T) {
	r := newRig(t)
	r.fs.put("a.txt", 4, 100)
	r.srv.lostNext = true
	r.batchOnce(t)
	if r.e.connection != "reconnecting" {
		t.Fatalf("connection = %q, want reconnecting", r.e.connection)
	}
	if r.e.failures != 1 {
		t.Fatalf("failures = %d after one loss, want 1", r.e.failures)
	}
	r.e.connectionLost(r.e.now(), errors.New("ssh exited 255"))
	if r.e.failures != 1 {
		t.Fatalf("failures = %d after the Closed signal of the same loss, want 1", r.e.failures)
	}
	if n := r.log.count("! CONNECTION LOST"); n != 1 {
		t.Fatalf("CONNECTION LOST printed %d times, want 1", n)
	}
}

func TestStaleClosedSignalAfterRedialIsDrained(t *testing.T) {
	r := newRig(t)
	r.e.connection = "reconnecting"
	r.e.failures = 2
	r.srv.closed <- errors.New("old process")
	r.e.applyRedial(r.e.now(), jobResult{kind: "redial"})
	if r.e.connection != "connected" {
		t.Fatalf("connection = %q after a good redial", r.e.connection)
	}
	if len(r.srv.closed) != 0 {
		t.Fatal("stale Closed signal left in the channel")
	}
}

func TestStateFileHasModeSinceAndIdle(t *testing.T) {
	r := newRig(t)
	r.e.writeState()
	ws, err := state.ReadWatchState(r.root)
	if err != nil {
		t.Fatal(err)
	}
	if ws.ModeSince == "" || ws.ModeSince != t0.Format(time.RFC3339) {
		t.Fatalf("modeSince = %q", ws.ModeSince)
	}
	if ws.Mode != "poll" || !ws.Idle || ws.Pending != 0 {
		t.Fatalf("state = %+v", ws)
	}
}

func TestLogLinesOfSendAndDelete(t *testing.T) {
	r := newRig(t)
	r.fs.put("a.txt", 4, 100)
	r.batchOnce(t)
	for _, want := range []string{"batch 1: sending 1 file(s), 4 B", "  sent a.txt  4 B", "batch 1 done: sent 1 file(s) 4 B in 0 ms"} {
		if !r.log.has(want) {
			t.Errorf("missing line %q", want)
		}
	}
	r.fs.remove("a.txt")
	r.batchOnce(t)
	for _, want := range []string{"batch 2: delete 1 file(s)", "  deleted a.txt", "batch 2 done: deleted 1 in 0 ms"} {
		if !r.log.has(want) {
			t.Errorf("missing line %q", want)
		}
	}
	if r.log.has("sending 0 file(s)") || r.log.has("sent 0 file(s)") {
		t.Fatal("zero parts are printed")
	}
}

func TestSkipAndConflictOnlyBatchPrintsDoneLine(t *testing.T) {
	r := newRig(t)
	r.srv.setFile("a.txt", xfer.ServerFile{Kind: 'f', Size: 5, Mtime: 100})
	r.fs.put("a.txt", 6, 100)
	r.batchOnce(t)
	if r.srv.uploadCount() != 0 {
		t.Fatal("a conflict was sent")
	}
	if !r.log.has("! CONFLICT a.txt") {
		t.Fatal("no conflict line")
	}
	if !r.log.has("batch 1 done: conflicts 1 in 0 ms") {
		t.Fatal("a conflict-only batch printed no done line")
	}
}

func TestDeleteGuardRechecksAbsentPathAfterGap(t *testing.T) {
	r := newRig(t)
	r.fs.put("a.txt", 4, 100)
	r.batchOnce(t)
	r.fs.remove("a.txt")
	r.clk.onSleep = func() { r.fs.put("a.txt", 4, 100) }
	res := r.batchOnce(t)
	r.clk.onSleep = nil
	if n := r.srv.uploadCount(); n != 1 {
		t.Fatalf("uploads = %d, want 1: a file that came back was deleted", n)
	}
	if !r.srv.hasFile("a.txt") {
		t.Fatal("the server copy was deleted")
	}
	if !res.requeue || !r.log.has("waiting: a.txt is still changing") {
		t.Fatal("the file was not treated as changing")
	}
}

func TestEventsOfIgnoredPathsNeverArmTheBatcher(t *testing.T) {
	r := newRig(t)
	r.e.d.Matcher = ignore.New([]string{"node_modules/"})
	for _, p := range []string{".sftpx", ".sftpx/log", ".sftpx/lock/state.json", "node_modules"} {
		r.e.addEvent(t0, Event{Path: p})
	}
	if n := r.e.batcher.Pending(); n != 0 {
		t.Fatalf("pending = %d after ignored events", n)
	}
	r.e.addEvent(t0, Event{Path: "a.txt"})
	if n := r.e.batcher.Pending(); n != 1 {
		t.Fatalf("pending = %d after a real event, want 1", n)
	}
	r.e.addEvent(t0, Event{Overflow: true})
	if !r.e.batcher.full {
		t.Fatal("overflow was dropped")
	}
}

func TestAddEventKeepsOverflowWithIgnoredMatcher(t *testing.T) {
	r := newRig(t)
	r.e.d.Matcher = ignore.New(nil)
	r.e.addEvent(t0, Event{Overflow: true})
	if !r.e.batcher.full {
		t.Fatal("overflow was filtered by the matcher")
	}
}

func containsStr(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
