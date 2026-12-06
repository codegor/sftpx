package watch

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"sftpx/internal/clock"
	"sftpx/internal/ignore"
	"sftpx/internal/scan"
	"sftpx/internal/state"
)

// Sig is what the engine last dealt with for one path (folders: the type only).
type Sig struct {
	Type  byte
	Size  int64
	Mtime float64
}

func sigOf(e scan.Entry) Sig {
	if e.Type == 'd' {
		return Sig{Type: 'd'}
	}
	return Sig{Type: e.Type, Size: e.Size, Mtime: e.Mtime}
}

type Deps struct {
	Clock    clock.Clock
	FS       FS
	Hub      *Hub
	Server   Server
	Log      Logger
	Asker    Asker
	Notify   Notifier
	Policy   FailPolicy
	Root     string
	Matcher  *ignore.Matcher
	Project  string
	Remote   string
	Settings Settings
	PID      int
	Mode     string
	Base     Baseline

	ModeReason string
	ProbeNote  string
	ProbeAt    time.Time
}

// Baseline is the start comparison that the state file keeps for `start` and `ps` (not asked again from the watch).
type Baseline struct {
	Same, Old     int
	RemoteMissing bool
}

type Outcome struct {
	Forced      bool
	Failed      bool
	Unconfirmed int
}

type job struct {
	kind  string
	n     int
	paths []string
	dirs  []string
	mem   map[string]bool
}

type answerMsg struct {
	paths []string
	dirs  []string
	ans   Answer
	err   error
}

type Engine struct {
	d Deps

	synced       map[string]Sig
	batcher      Batcher
	memConflicts map[string]bool
	problems     map[string]state.WatchProblem
	warned       map[string]bool
	hintShown    bool
	folderHint   bool
	carry        int
	waiting      map[string]bool
	waitingDirs  map[string]bool
	open         []string
	asking       bool
	answers      chan answerMsg
	jobs         []job
	running      *job
	cancelJob    context.CancelFunc
	workDone     chan jobResult
	failures     int
	retryAt      time.Time
	connection   string
	connNote     string
	lostAt       time.Time
	batches      int
	sentFiles    int
	lastBatch    time.Time
	lastSync     time.Time
	lastSyncN    int
	dirty        bool
	lastWrite    time.Time
	seq          int64
	started      time.Time
	outcome      Outcome
	stopReq      chan struct{}
	forceReq     chan struct{}
	stopOnce     sync.Once
	forceOnce    sync.Once
	stopping     bool
	flushNeed    map[string]int
	flushed      []string

	mode       string
	modeReason string
	modeSince  time.Time
	probeNote  string
	lastProbe  time.Time
	batchOK    int
	ctlMu      sync.Mutex
	ctlQ       []func(now time.Time)
	ctlWake    chan struct{}
	ignoreStop bool
}

func NewEngine(d Deps) *Engine {
	e := &Engine{
		d:            d,
		synced:       map[string]Sig{},
		memConflicts: map[string]bool{},
		problems:     map[string]state.WatchProblem{},
		warned:       map[string]bool{},
		waiting:      map[string]bool{},
		waitingDirs:  map[string]bool{},
		answers:      make(chan answerMsg, 8),
		workDone:     make(chan jobResult, 1),
		batcher:      Batcher{Quiet: d.Settings.Quiet, MaxWait: d.Settings.MaxWait},
		connection:   "connected",
		stopReq:      make(chan struct{}),
		forceReq:     make(chan struct{}),
		dirty:        true,
		flushNeed:    map[string]int{},
	}
	e.mode, e.modeReason, e.probeNote, e.lastProbe = d.Mode, d.ModeReason, d.ProbeNote, d.ProbeAt
	if d.Clock != nil {
		e.modeSince = d.Clock.Now()
	}
	e.ctlWake = make(chan struct{}, 1)
	e.ignoreStop = ignoreStopFile()
	return e
}

// SetBaseline takes the local scan as "already dealt with": only later changes are sent.
func (e *Engine) SetBaseline(entries []scan.Entry) {
	for _, en := range entries {
		e.synced[en.Path] = sigOf(en)
	}
}

// Stop asks for a graceful end: the running batch gets Settings.StopGrace to finish.
func (e *Engine) Stop() {
	e.stopOnce.Do(func() { close(e.stopReq) })
}

// Force cancels the running batch at once.
func (e *Engine) Force() {
	e.forceOnce.Do(func() { close(e.forceReq) })
}

func (e *Engine) now() time.Time { return e.d.Clock.Now() }

func (e *Engine) backoff() time.Duration {
	r := e.d.Settings.Retry
	if len(r) == 0 {
		return time.Second
	}
	i := e.failures
	if i >= len(r) {
		i = len(r) - 1
	}
	return r[i]
}

// Run runs the watch until Stop, Force, a cancelled ctx or a source failure ends it.
func (e *Engine) Run(ctx context.Context) Outcome {
	e.started = e.now()
	hk := e.d.Clock.NewTicker(e.d.Settings.Housekeeping)
	defer hk.Stop()
	events := e.d.Hub.Events()
	errs := e.d.Hub.Errors()
	closed := e.d.Server.Closed()
	var grace clock.Timer
	var graceC <-chan time.Time
	graceArmed := false
	defer func() {
		if graceArmed {
			grace.Stop()
		}
	}()
	e.writeState()
	for {
		now := e.now()
		if !e.stopping {
			e.maybeRun(ctx, now)
		}
		e.maybeAsk(ctx)

		var wake time.Time
		hasWake := false
		if dl, ok := e.batcher.Deadline(); ok {
			wake, hasWake = dl, true
		}
		if !e.retryAt.IsZero() && e.retryAt.After(now) && (!hasWake || e.retryAt.Before(wake)) {
			wake, hasWake = e.retryAt, true
		}
		var dlC <-chan time.Time
		var dl clock.Timer
		hasDl := hasWake && wake.After(now)
		if hasDl {
			dl = e.d.Clock.NewTimer(wake.Sub(now))
			dlC = dl.C
		}

		exit := false
		select {
		case ev, ok := <-events:
			if !ok {
				events = nil
				e.requestStop(now)
				break
			}
			e.addEvent(now, ev)
		case se := <-errs:
			e.d.Log.Problem(fmt.Sprintf("! EVENTS SOURCE ERROR: %v", se.Err))
			if e.d.Policy.OnSourceError(se) {
				e.outcome.Failed = true
				e.requestStop(now)
			}
		case <-e.ctlWake:
			e.runCtl(now)
		case err := <-closed:
			e.connectionLost(now, err)
		case r := <-e.workDone:
			e.apply(now, r)
		case msg := <-e.answers:
			e.answered(now, msg)
		case <-dlC:
		case <-hk.C:
			e.housekeeping(now)
		case <-e.stopReq:
			e.requestStop(now)
		case <-e.forceReq:
			e.forceCancel()
		case <-graceC:
			graceC = nil
			e.forceCancel()
		case <-ctx.Done():
			e.forceCancel()
			exit = true
		}
		if hasDl {
			dl.Stop()
		}
		if e.stopping && e.running != nil && !graceArmed {
			grace = e.d.Clock.NewTimer(e.d.Settings.StopGrace)
			graceC = grace.C
			graceArmed = true
		}
		if exit || (e.stopping && e.running == nil) {
			break
		}
	}
	e.finish()
	return e.outcome
}

func (e *Engine) forceCancel() {
	if e.cancelJob != nil {
		e.outcome.Forced = true
		e.cancelJob()
	}
}

func (e *Engine) requestStop(now time.Time) {
	if e.stopping {
		return
	}
	e.stopping = true
	e.d.Hub.Close()
	if e.running != nil {
		e.d.Log.Info("stopping: finishing the batch in progress (Ctrl+C again cancels it)")
	} else {
		e.d.Log.Info("stopping")
	}
}

func (e *Engine) finish() {
	if n := e.batcher.Pending() + e.carry; n > 0 {
		e.d.Log.Problem(fmt.Sprintf(`! %d change(s) were still waiting and were not sent; run "sftpx up" to send them`, n))
	}
	e.d.Log.Info(fmt.Sprintf("stopped: %s, watched %s, %d batch(es), %d file(s) sent",
		e.d.Project, durText(e.now().Sub(e.started)), e.batches, e.sentFiles))
	e.writeState()
}

// addEvent drops events of ignored paths. Windows also reports the .sftpx folder itself when a file inside it
// changes, so the folder form of the match is needed too; without it every log write wakes a batch.
func (e *Engine) addEvent(now time.Time, ev Event) {
	if !ev.Overflow && e.d.Matcher != nil && (e.d.Matcher.Match(ev.Path, false) || e.d.Matcher.Match(ev.Path, true)) {
		return
	}
	e.batcher.Add(now, ev)
}

// connectionLost handles the Closed signal. A batch or a redial that failed has already marked the connection
// down, and its process death reports here too: that second report is the same loss and is ignored.
func (e *Engine) connectionLost(now time.Time, err error) {
	if e.stopping || e.connection == "reconnecting" {
		return
	}
	detail := "connection closed"
	if err != nil {
		detail = err.Error()
	}
	e.markDown(now, detail)
	e.retryAt = now.Add(e.backoff())
	e.failures++
}

// markDown moves the connection to reconnecting. The LOST line is printed only for the first loss.
func (e *Engine) markDown(now time.Time, detail string) {
	if e.connection == "connected" {
		e.lostAt = now
		e.d.Log.Problem(fmt.Sprintf("! CONNECTION LOST  %s  reconnecting in %s", detail, secText(e.backoff())))
	}
	e.connection = "reconnecting"
	e.connNote = detail
	e.dirty = true
}

func (e *Engine) drainClosed() {
	ch := e.d.Server.Closed()
	for {
		select {
		case <-ch:
		default:
			return
		}
	}
}

func (e *Engine) maybeRun(ctx context.Context, now time.Time) {
	if e.running != nil {
		return
	}
	if e.connection == "reconnecting" {
		if !now.Before(e.retryAt) {
			e.start(ctx, job{kind: "redial"})
		}
		return
	}
	if len(e.jobs) > 0 {
		j := e.jobs[0]
		e.jobs = e.jobs[1:]
		e.start(ctx, j)
		return
	}
	if now.Before(e.retryAt) || !e.batcher.Due(now) {
		return
	}
	e.batcher.Take()
	e.batches++
	e.lastBatch = now
	e.start(ctx, job{kind: "batch", n: e.batches, mem: e.copyMem()})
}

func (e *Engine) start(ctx context.Context, j job) {
	jctx, cancel := context.WithCancel(ctx)
	e.cancelJob = cancel
	e.running = &j
	go func() {
		var r jobResult
		switch j.kind {
		case "batch":
			r = e.batch(jctx, j)
		case "delete":
			r = e.deleteRun(jctx, j)
		default:
			r = jobResult{kind: "redial", err: e.d.Server.Redial(jctx)}
		}
		e.workDone <- r
	}()
}

func (e *Engine) apply(now time.Time, r jobResult) {
	e.running = nil
	if e.cancelJob != nil {
		e.cancelJob()
		e.cancelJob = nil
	}
	e.dirty = true
	switch r.kind {
	case "batch":
		e.applyBatch(now, r)
	case "delete":
		e.applyDelete(now, r)
	default:
		e.applyRedial(now, r)
	}
}

func (e *Engine) applyRedial(now time.Time, r jobResult) {
	if r.err != nil {
		e.failures++
		e.retryAt = now.Add(e.backoff())
		e.d.Log.Problem(fmt.Sprintf("! CONNECTION still down (attempt %d): %v  next try in %s", e.failures, r.err, secText(e.retryAt.Sub(now))))
		return
	}
	e.drainClosed()
	e.connection = "connected"
	e.connNote = ""
	if !e.lostAt.IsZero() {
		e.d.Log.Info("connected again after " + secText(now.Sub(e.lostAt)))
		e.lostAt = time.Time{}
	}
	e.failures = 0
}

// applyCommon applies what every job result carries: synced advances, problems, conflicts, held deletes and
// folders, and the sent and deleted counters.
func (e *Engine) applyCommon(now time.Time, r jobResult) {
	for p, s := range r.advance {
		if s == nil {
			delete(e.synced, p)
		} else {
			e.synced[p] = *s
		}
	}
	for _, p := range r.clearProblems {
		delete(e.problems, p)
	}
	for _, pr := range r.problems {
		e.problems[pr.Path] = pr
	}
	for _, p := range r.memConflicts {
		e.memConflicts[p] = true
	}
	e.holdDeletes(r.holdDeletes)
	for _, d := range r.holdDirs {
		e.waitingDirs[d] = true
	}
	e.sentFiles += r.sentN
	if r.sentN > 0 || r.deletedN > 0 {
		e.lastSync = now
		e.lastSyncN = r.sentN + r.deletedN
	}
	e.outcome.Unconfirmed += r.unconfirmed
}

// applyBatch: a failed batch advances only what the server confirmed or what a question holds; everything
// else stays pending, so the next batch decides it again (7.9).
func (e *Engine) applyBatch(now time.Time, r jobResult) {
	if r.failed {
		for p := range r.advance {
			if !r.keep[p] {
				delete(r.advance, p)
			}
		}
	}
	e.applyCommon(now, r)
	e.carry = r.carry
	if r.requeue {
		e.batcher.Requeue(now)
	}
	if !r.failed {
		e.batchOK = max(e.batchOK, r.n)
		e.failures = 0
		return
	}
	e.failJob(now, fmt.Sprintf("BATCH %d", r.n), r.reason, r.connection)
	e.batcher.Requeue(now)
}

func (e *Engine) applyDelete(now time.Time, r jobResult) {
	e.applyCommon(now, r)
	e.holdDeletes(r.retry)
	if !r.failed {
		e.failures = 0
		return
	}
	e.failJob(now, "DELETES", r.reason, r.connection)
}

// failJob reports a failed job and schedules the retry. The Closed signal of a lost connection can arrive before
// the failed job: it has then printed the loss, counted the failure and set retryAt, so the job is the same loss
// and counts nothing again.
func (e *Engine) failJob(now time.Time, label, reason string, connection bool) {
	counted := connection && e.connection == "reconnecting"
	wait := e.backoff()
	if counted {
		wait = max(e.retryAt.Sub(now), 0)
	}
	e.d.Log.Problem(fmt.Sprintf("! %s FAILED: %s; retrying in %s", label, reason, secText(wait)))
	if counted {
		return
	}
	if connection {
		e.markDown(now, reason)
	}
	e.retryAt = now.Add(wait)
	e.failures++
}

func (e *Engine) holdDeletes(paths []string) {
	for _, p := range paths {
		e.waiting[p] = true
	}
}

func (e *Engine) maybeAsk(ctx context.Context) {
	if e.asking || len(e.waiting) == 0 || e.stopping || e.now().Before(e.retryAt) {
		return
	}
	paths := sortedKeys(e.waiting)
	dirs := sortedKeys(e.waitingDirs)
	e.waiting = map[string]bool{}
	e.waitingDirs = map[string]bool{}
	e.open = paths
	e.asking = true
	e.dirty = true
	e.d.Log.Info(fmt.Sprintf("delete question: %s on %s wait for an answer", nFiles(len(paths)), e.d.Remote))
	go func() {
		ans, err := e.d.Asker.ConfirmDeletes(ctx, e.d.Project, e.d.Remote, paths)
		select {
		case e.answers <- answerMsg{paths: paths, dirs: dirs, ans: ans, err: err}:
		case <-ctx.Done():
		}
	}()
}

func (e *Engine) answered(now time.Time, msg answerMsg) {
	e.asking = false
	e.open = nil
	e.dirty = true
	switch {
	case msg.err != nil:
		e.d.Log.Problem(fmt.Sprintf("! DELETES HELD: %s were deleted here but are still on %s; there is no window to ask in, so nothing was deleted. To delete them on the server run: sftpx up --delete", nFiles(len(msg.paths)), e.d.Remote))
		e.d.Notify.DeletesHeld(len(msg.paths), "no desktop")
	case msg.ans == Yes:
		e.jobs = append(e.jobs, job{kind: "delete", paths: msg.paths, dirs: msg.dirs, mem: e.copyMem()})
	default:
		e.d.Log.Info(fmt.Sprintf(`deletes refused: %s stay on the server (sftpx diff shows them as "only remote")`, nFiles(len(msg.paths))))
	}
}

func (e *Engine) copyMem() map[string]bool {
	mem := make(map[string]bool, len(e.memConflicts))
	for p := range e.memConflicts {
		mem[p] = true
	}
	return mem
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (e *Engine) housekeeping(now time.Time) {
	if !e.ignoreStop && state.StopRequested(e.d.Root) {
		e.requestStop(now)
	}
	e.serviceFlush(now)
	if e.dirty || now.Sub(e.lastWrite) >= 5*time.Second {
		e.writeState()
	}
}

func (e *Engine) writeState() {
	ws := state.WatchState{
		PID:            e.d.PID,
		Started:        e.started.Format(time.RFC3339),
		Mode:           e.mode,
		Connection:     e.connection,
		ConnectionNote: e.connNote,
		ServerPID:      e.d.Server.ServerPID(),
		Batches:        e.batches,
		SentFiles:      e.sentFiles,
		Problems:       []state.WatchProblem{},
		LastSyncFiles:  e.lastSyncN,
		Pending:        e.batcher.Pending() + e.carry,
		HeldDeletes:    len(e.open) + len(e.waiting),
		Idle:           e.running == nil && !e.batcher.Queued() && e.carry == 0 && e.connection == "connected" && len(e.jobs) == 0 && !e.now().Before(e.retryAt),
	}
	ws.ModeReason, ws.ProbeNote = e.modeReason, e.probeNote
	ws.ModeSince = e.modeSince.Format(time.RFC3339)
	if !e.lastProbe.IsZero() {
		ws.LastProbe = e.lastProbe.Format(time.RFC3339)
	}
	ws.BaseSame, ws.BaseOld, ws.RemoteMissing = e.d.Base.Same, e.d.Base.Old, e.d.Base.RemoteMissing
	ws.Flushed = append([]string{}, e.flushed...)
	if !e.lastBatch.IsZero() {
		ws.LastBatch = e.lastBatch.Format(time.RFC3339)
	}
	if !e.lastSync.IsZero() {
		ws.LastSync = e.lastSync.Format(time.RFC3339)
	}
	ws.Conflicts = len(state.ListConflicts(e.d.Root)) + len(e.memConflicts)
	keys := make([]string, 0, len(e.problems))
	for k := range e.problems {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		ws.Problems = append(ws.Problems, e.problems[k])
	}
	e.seq++
	ws.Seq = e.seq
	now := e.now()
	if err := state.WriteWatchState(e.d.Root, ws, now); err != nil {
		e.dirty = true
		return
	}
	e.dirty = false
	e.lastWrite = now
}

func nFiles(n int) string {
	return fmt.Sprintf("%d file(s)", n)
}

func secText(d time.Duration) string {
	return fmt.Sprintf("%d s", int((d+time.Second/2)/time.Second))
}

func durText(d time.Duration) string {
	whole := int((d + time.Second/2) / time.Second)
	if whole < 60 {
		return fmt.Sprintf("%d s", whole)
	}
	return fmt.Sprintf("%d min %d s", whole/60, whole%60)
}

func sizeText(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1<<20:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	case n < 1<<30:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
}
