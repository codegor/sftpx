package browse

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"sftpx/internal/term"
)

// step is one key. ready (optional) must hold before the key is given: until then Next times out, so the loop goes on
// and a listing can finish. before (optional) runs when the key is given.
type step struct {
	k      term.Key
	ready  func() bool
	before func()
}

// stepKeys gives the steps in order, then io.EOF; with hold it times out forever instead (the loop ends by a quit).
type stepKeys struct {
	steps    []step
	leftover []byte
	hold     bool
	waited   int
}

var errStepNeverReady = errors.New("a scripted key never became ready")

func (s *stepKeys) Next(wait time.Duration) (term.Key, error) {
	if len(s.steps) == 0 {
		if s.hold {
			time.Sleep(time.Millisecond)
			return term.Key{}, nil
		}
		return term.Key{}, io.EOF
	}
	st := s.steps[0]
	if st.ready != nil && !st.ready() {
		s.waited++
		if s.waited > 5000 {
			return term.Key{}, errStepNeverReady
		}
		time.Sleep(time.Millisecond)
		return term.Key{}, nil
	}
	s.steps = s.steps[1:]
	s.waited = 0
	if st.before != nil {
		st.before()
	}
	return st.k, nil
}

func (s *stepKeys) Leftover() []byte { return s.leftover }

type fakeScreen struct {
	cols, rows int
	enters     int
	leaves     int
	frames     [][]term.Line
}

func (f *fakeScreen) Enter() { f.enters++ }

func (f *fakeScreen) Leave() { f.leaves++ }

func (f *fakeScreen) Draw(lines []term.Line) { f.frames = append(f.frames, lines) }

func (f *fakeScreen) Size() (int, int) { return f.cols, f.rows }

func (f *fakeScreen) last() []term.Line { return f.frames[len(f.frames)-1] }

func (f *fakeScreen) lastText() string { return joinText(f.last()) }

func joinText(lines []term.Line) string {
	var b strings.Builder
	for _, l := range lines {
		b.WriteString(l.Text + "\n")
	}
	return b.String()
}

// fakeLister answers from dirs. A dir in block waits for its context; with ignoreCtx it still answers afterwards.
type fakeLister struct {
	dirs      map[string]Dir
	block     map[string]bool
	errs      map[string]error
	panicOn   string
	ignoreCtx bool
	active    atomic.Int32
	mu        sync.Mutex
	calls     []string
	ctxErr    error
}

func (f *fakeLister) List(ctx context.Context, dir string) (Dir, error) {
	f.active.Add(1)
	defer f.active.Add(-1)
	f.mu.Lock()
	f.calls = append(f.calls, dir)
	f.mu.Unlock()
	if dir == f.panicOn {
		panic("lister boom")
	}
	if f.block[dir] {
		<-ctx.Done()
		f.mu.Lock()
		f.ctxErr = ctx.Err()
		f.mu.Unlock()
		if !f.ignoreCtx {
			return Dir{}, ctx.Err()
		}
	}
	if err := f.errs[dir]; err != nil {
		return Dir{}, err
	}
	return f.dirs[dir], nil
}

func (f *fakeLister) called(dir string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if c == dir {
			return true
		}
	}
	return false
}

func fixtureLister() *fakeLister {
	return &fakeLister{dirs: map[string]Dir{
		".": {Path: ".", Owner: "alex", Writable: true, Entries: []Entry{
			{Name: "aaa", Kind: 'd', Owner: "alex", Writable: true},
			{Name: "README.md", Kind: 'f', Size: 6, Owner: "alex", Writable: true},
		}},
		"aaa": {Path: "aaa", Owner: "alex", Writable: true, Entries: []Entry{
			{Name: "x.txt", Kind: 'f', Size: 1, Owner: "alex", Writable: true},
		}},
	}}
}

// waitFor is the ready condition of a step; what names it for a failure message.
func waitFor(what string, cond func() bool) func() bool {
	return cond
}

func hasFrame(s *fakeScreen, text string) func() bool {
	return func() bool {
		return len(s.frames) > 0 && strings.Contains(s.lastText(), text)
	}
}

func deps(keys term.KeyReader, s *fakeScreen, l Lister) Deps {
	return Deps{Keys: keys, Screen: s, Lister: l, Remote: "srv:/var/www/project", Start: ".", Now: time.Now}
}

func TestRunQuitLeavesOnce(t *testing.T) {
	s := &fakeScreen{cols: 80, rows: 24}
	keys := &stepKeys{steps: []step{{k: term.Key{Kind: term.KeyRune, Rune: 'q'}}}}
	res, err := Run(context.Background(), deps(keys, s, fixtureLister()))
	if err != nil || res.Choice != nil {
		t.Fatalf("res %+v, err %v", res, err)
	}
	if s.enters != 1 || s.leaves != 1 {
		t.Errorf("enter %d, leave %d", s.enters, s.leaves)
	}
}

func TestRunChoosesHighlightedFileAndFolder(t *testing.T) {
	s := &fakeScreen{cols: 80, rows: 24}
	keys := &stepKeys{steps: []step{
		{k: term.Key{Kind: term.KeyNone}, ready: waitFor("the root", hasFrame(s, "README.md"))},
		{k: term.Key{Kind: term.KeyDown}},
		{k: term.Key{Kind: term.KeyRune, Rune: 'd'}},
	}}
	res, err := Run(context.Background(), deps(keys, s, fixtureLister()))
	if err != nil || res.Choice == nil || res.Choice.Path != "README.md" || res.Choice.IsDir {
		t.Fatalf("choice %+v, err %v", res.Choice, err)
	}
}

func TestRunEscWhileLoadingCancelsTheListing(t *testing.T) {
	s := &fakeScreen{cols: 80, rows: 24}
	l := fixtureLister()
	l.block = map[string]bool{"aaa": true}
	keys := &stepKeys{steps: []step{
		{k: term.Key{Kind: term.KeyNone}, ready: waitFor("the root", hasFrame(s, "README.md"))},
		{k: term.Key{Kind: term.KeyEnter}},
		{k: term.Key{Kind: term.KeyEsc}, ready: waitFor("aaa to start", func() bool { return l.called("aaa") })},
		{k: term.Key{Kind: term.KeyRune, Rune: 'q'}},
	}}
	if _, err := Run(context.Background(), deps(keys, s, l)); err != nil {
		t.Fatal(err)
	}
	if l.ctxErr != context.Canceled {
		t.Errorf("the lister saw %v, want context.Canceled", l.ctxErr)
	}
	if !strings.Contains(s.lastText(), "cancelled") || !strings.Contains(s.lastText(), "download this folder: .") {
		t.Errorf("after Esc the root should stay with the status cancelled:\n%s", s.lastText())
	}
}

func TestRunDropsResultOfCancelledListing(t *testing.T) {
	s := &fakeScreen{cols: 80, rows: 24}
	l := fixtureLister()
	l.block = map[string]bool{"aaa": true}
	l.ignoreCtx = true
	keys := &stepKeys{steps: []step{
		{k: term.Key{Kind: term.KeyNone}, ready: waitFor("the root", hasFrame(s, "README.md"))},
		{k: term.Key{Kind: term.KeyEnter}},
		{k: term.Key{Kind: term.KeyEsc}, ready: waitFor("aaa to start", func() bool { return l.called("aaa") })},
		{k: term.Key{Kind: term.KeyNone}},
		{k: term.Key{Kind: term.KeyRune, Rune: 'q'}},
	}}
	if _, err := Run(context.Background(), deps(keys, s, l)); err != nil {
		t.Fatal(err)
	}
	for _, f := range s.frames {
		if strings.Contains(joinText(f), "x.txt") {
			t.Fatal("the result of the cancelled listing was shown")
		}
	}
}

func TestRunLeavesAfterFirstListingError(t *testing.T) {
	s := &fakeScreen{cols: 80, rows: 24}
	boom := errors.New("ssh to srv failed")
	l := fixtureLister()
	l.errs = map[string]error{".": boom}
	keys := &stepKeys{hold: true}
	_, err := Run(context.Background(), deps(keys, s, l))
	if !errors.Is(err, boom) {
		t.Fatalf("err %v, want the listing error", err)
	}
	if s.leaves != 1 {
		t.Errorf("leave called %d times", s.leaves)
	}
}

func TestRunLeavesAndRepanicsWhenListerPanics(t *testing.T) {
	s := &fakeScreen{cols: 80, rows: 24}
	l := fixtureLister()
	l.panicOn = "."
	keys := &stepKeys{hold: true}
	var got any
	func() {
		defer func() { got = recover() }()
		Run(context.Background(), deps(keys, s, l))
	}()
	if got != "lister boom" {
		t.Fatalf("panic value %v, want the lister's panic raised again", got)
	}
	if s.enters != 1 || s.leaves != 1 {
		t.Errorf("enter %d, leave %d: the terminal was not restored", s.enters, s.leaves)
	}
}

func TestRunContextCancelReturnsCanceled(t *testing.T) {
	s := &fakeScreen{cols: 80, rows: 24}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	keys := &stepKeys{steps: []step{{k: term.Key{Kind: term.KeyNone}, before: cancel}}}
	_, err := Run(ctx, deps(keys, s, fixtureLister()))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v, want context.Canceled", err)
	}
	if s.leaves != 1 {
		t.Errorf("leave called %d times", s.leaves)
	}
}

func TestRunWaitsForListingBeforeReturn(t *testing.T) {
	s := &fakeScreen{cols: 80, rows: 24}
	l := fixtureLister()
	l.block = map[string]bool{"aaa": true}
	keys := &stepKeys{steps: []step{
		{k: term.Key{Kind: term.KeyNone}, ready: waitFor("the root", hasFrame(s, "README.md"))},
		{k: term.Key{Kind: term.KeyEnter}},
		{k: term.Key{Kind: term.KeyRune, Rune: 'q'}, ready: waitFor("aaa to start", func() bool { return l.called("aaa") })},
		{k: term.Key{Kind: term.KeyRune, Rune: 'q'}},
	}}
	if _, err := Run(context.Background(), deps(keys, s, l)); err != nil {
		t.Fatal(err)
	}
	if n := l.active.Load(); n != 0 {
		t.Errorf("%d listing(s) still running after Run returned", n)
	}
}

func TestRunLeftoverIsPassedOn(t *testing.T) {
	s := &fakeScreen{cols: 80, rows: 24}
	keys := &stepKeys{steps: []step{{k: term.Key{Kind: term.KeyRune, Rune: 'q'}}}, leftover: []byte("y\n")}
	res, err := Run(context.Background(), deps(keys, s, fixtureLister()))
	if err != nil || string(res.Leftover) != "y\n" {
		t.Fatalf("leftover %q, err %v", res.Leftover, err)
	}
}

func TestRunInputClosedIsAnError(t *testing.T) {
	s := &fakeScreen{cols: 80, rows: 24}
	_, err := Run(context.Background(), deps(&stepKeys{}, s, fixtureLister()))
	if !errors.Is(err, ErrInputClosed) {
		t.Fatalf("err %v, want ErrInputClosed", err)
	}
	if s.leaves != 1 {
		t.Errorf("leave called %d times", s.leaves)
	}
}

func TestRunRedrawsOnResize(t *testing.T) {
	s := &fakeScreen{cols: 80, rows: 24}
	keys := &stepKeys{steps: []step{
		{k: term.Key{Kind: term.KeyNone}, ready: waitFor("the root", hasFrame(s, "README.md"))},
		{k: term.Key{Kind: term.KeyNone}, before: func() { s.rows = 30 }},
		{k: term.Key{Kind: term.KeyRune, Rune: 'q'}},
	}}
	if _, err := Run(context.Background(), deps(keys, s, fixtureLister())); err != nil {
		t.Fatal(err)
	}
	if n := len(s.last()); n != 30 {
		t.Errorf("last frame has %d lines after the resize, want 30", n)
	}
}

func TestRunHintIsShownUntilFirstKey(t *testing.T) {
	s := &fakeScreen{cols: 80, rows: 24}
	d := deps(&stepKeys{steps: []step{
		{k: term.Key{Kind: term.KeyNone}, ready: waitFor("the root", hasFrame(s, "README.md"))},
		{k: term.Key{Kind: term.KeyRune, Rune: 'j'}},
		{k: term.Key{Kind: term.KeyRune, Rune: 'q'}},
	}}, s, fixtureLister())
	d.Hint = "HINT-TEXT"
	if _, err := Run(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	statusOf := func(f []term.Line) string { return f[len(f)-2].Text }
	if got := statusOf(s.frames[0]); !strings.Contains(got, "connecting to") || strings.Contains(got, "HINT-TEXT") {
		t.Errorf("the loading frame must show the connecting status, not the hint: %q", got)
	}
	shown := false
	for _, f := range s.frames {
		if strings.Contains(joinText(f), "README.md") && strings.Contains(statusOf(f), "HINT-TEXT") {
			shown = true
			break
		}
	}
	if !shown {
		t.Error("no frame with the listing shows the hint before the first key")
	}
	if strings.Contains(s.lastText(), "HINT-TEXT") {
		t.Error("the hint is still shown after a key")
	}
}

func TestRunSyncListerGivesSameResult(t *testing.T) {
	s := &fakeScreen{cols: 80, rows: 24}
	keys := &stepKeys{steps: []step{
		{k: term.Key{Kind: term.KeyNone}},
		{k: term.Key{Kind: term.KeyNone}},
		{k: term.Key{Kind: term.KeyRune, Rune: 'd'}},
	}}
	d := deps(keys, s, fixtureLister())
	d.Sync = true
	res, err := Run(context.Background(), d)
	if err != nil || res.Choice == nil || res.Choice.Path != "aaa" || !res.Choice.IsDir {
		t.Fatalf("sync choice %+v, err %v", res.Choice, err)
	}
}
