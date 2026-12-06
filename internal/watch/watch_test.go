package watch

import (
	"testing"
	"time"

	"sftpx/internal/scan"
	"sftpx/internal/state"
	"sftpx/internal/xfer"
)

var t0 = time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)

func TestBatcherQuietAndMaxWait(t *testing.T) {
	b := &Batcher{Quiet: 2 * time.Second, MaxWait: 10 * time.Second}
	if b.Due(t0) {
		t.Fatal("empty batcher is due")
	}
	b.Add(t0, Event{Path: "a", Kind: Create})
	if b.Due(t0.Add(1900 * time.Millisecond)) {
		t.Fatal("due before quiet")
	}
	if !b.Due(t0.Add(2 * time.Second)) {
		t.Fatal("not due after quiet")
	}
	for i := 1; i <= 12; i++ {
		b.Add(t0.Add(time.Duration(i)*time.Second), Event{Path: "a", Kind: Write})
	}
	if !b.Due(t0.Add(10 * time.Second)) {
		t.Fatal("max wait did not make it due under continuous events")
	}
	if dl, ok := b.Deadline(); !ok || !dl.Equal(t0.Add(10*time.Second)) {
		t.Fatalf("deadline = %v %v", dl, ok)
	}
}

func TestBatcherLastEventWinsAndTake(t *testing.T) {
	b := &Batcher{Quiet: time.Second, MaxWait: time.Minute}
	b.Add(t0, Event{Path: "x", Kind: Create})
	b.Add(t0, Event{Path: "x", Kind: Remove})
	b.Add(t0, Event{Path: "a", Kind: Write})
	batch := b.Take()
	if len(batch.Events) != 2 || batch.Events[0].Path != "a" || batch.Events[1].Kind != Remove {
		t.Fatalf("batch = %+v", batch.Events)
	}
	if b.Pending() != 0 || b.Due(t0.Add(time.Hour)) {
		t.Fatal("Take did not clear")
	}
}

func TestBatcherOverflowMakesFullBatch(t *testing.T) {
	b := &Batcher{Quiet: time.Second, MaxWait: time.Minute}
	b.Add(t0, Event{Overflow: true})
	batch := b.Take()
	if !batch.Full || len(batch.Events) != 0 {
		t.Fatalf("batch = %+v", batch)
	}
}

func TestDecideTable(t *testing.T) {
	base := Settings{Create: true, Update: true, Delete: true, TolSec: 2}
	file := func(size int64, mtime float64) scan.Entry {
		return scan.Entry{Path: "a", Type: 'f', Size: size, Mtime: mtime}
	}
	srv := func(kind byte, size int64, mtime float64) xfer.ServerFile {
		return xfer.ServerFile{Kind: kind, Size: size, Mtime: mtime}
	}
	rec := state.Rec{Size: 5, Mtime: 100}
	cases := []struct {
		name string
		in   Input
		s    Settings
		want Action
	}{
		{"new file sent", Input{LocalHere: true, Local: file(5, 100)}, base, ActSend},
		{"update sent when manifest matches", Input{LocalHere: true, Local: file(6, 100), Synced: true, Manifest: rec, HasManifest: true, ServerHere: true, Server: srv('f', 5, 100)}, base, ActSend},
		{"echo when server equals local exactly", Input{LocalHere: true, Local: file(5, 100), Synced: true, ServerHere: true, Server: srv('f', 5, 100)}, base, ActEcho},
		{"echo needs the exact whole second", Input{LocalHere: true, Local: file(5, 101), Synced: true, ServerHere: true, Server: srv('f', 5, 100)}, base, ActConflict},
		{"echo with fraction is not an echo", Input{LocalHere: true, Local: file(5, 100.5), ServerHere: true, Server: srv('f', 5, 100)}, base, ActConflict},
		{"down written file with manifest is an echo", Input{LocalHere: true, Local: file(5, 100), Synced: true, Manifest: rec, HasManifest: true, ServerHere: true, Server: srv('f', 5, 100)}, base, ActEcho},
		{"second save within tolerance is sent", Input{LocalHere: true, Local: file(5, 101.3), Synced: true, Manifest: state.Rec{Size: 5, Mtime: 100}, HasManifest: true, ServerHere: true, Server: srv('f', 5, 100)}, base, ActSend},
		{"same size second save with manifest is sent", Input{LocalHere: true, Local: file(5, 102), Synced: true, Manifest: state.Rec{Size: 5, Mtime: 100}, HasManifest: true, ServerHere: true, Server: srv('f', 5, 100)}, base, ActSend},
		{"zero byte echo", Input{LocalHere: true, Local: file(0, 100), Synced: true, ServerHere: true, Server: srv('f', 0, 100)}, base, ActEcho},
		{"size differs with equal mtime and manifest is sent", Input{LocalHere: true, Local: file(6, 100), Synced: true, Manifest: state.Rec{Size: 5, Mtime: 100}, HasManifest: true, ServerHere: true, Server: srv('f', 5, 100)}, base, ActSend},
		{"server changed since sync is a conflict", Input{LocalHere: true, Local: file(6, 100), Synced: true, Manifest: rec, HasManifest: true, ServerHere: true, Server: srv('f', 9, 100)}, base, ActConflict},
		{"never synced different server file is a conflict", Input{LocalHere: true, Local: file(6, 100), ServerHere: true, Server: srv('f', 9, 100)}, base, ActConflict},
		{"server folder is a conflict", Input{LocalHere: true, Local: file(6, 100), ServerHere: true, Server: srv('d', 0, 0)}, base, ActConflict},
		{"create off skips", Input{LocalHere: true, Local: file(5, 100)}, Settings{Update: true, Delete: true, TolSec: 2}, ActSkip},
		{"update off skips", Input{LocalHere: true, Local: file(5, 100), Synced: true}, Settings{Create: true, Delete: true, TolSec: 2}, ActSkip},
		{"delete off skips", Input{Manifest: rec, HasManifest: true}, Settings{Create: true, Update: true, TolSec: 2}, ActSkip},
		{"local gone without manifest drops", Input{}, base, ActNone},
		{"local gone and server gone forgets", Input{Manifest: rec, HasManifest: true}, base, ActForget},
		{"local gone and server equal deletes", Input{Manifest: rec, HasManifest: true, ServerHere: true, Server: srv('f', 5, 100)}, base, ActDelete},
		{"local gone and server changed conflicts", Input{Manifest: rec, HasManifest: true, ServerHere: true, Server: srv('f', 7, 100)}, base, ActConflict},
		{"held path is held", Input{Held: true, LocalHere: true, Local: file(5, 100)}, base, ActHold},
		{"link is dropped", Input{LocalHere: true, Local: scan.Entry{Type: 'l'}}, base, ActNone},
		{"tolerance edge without manifest is not an echo", Input{LocalHere: true, Local: file(5, 102), Synced: true, ServerHere: true, Server: srv('f', 5, 100)}, base, ActConflict},
		{"tolerance beyond differs", Input{LocalHere: true, Local: file(5, 102.5), Synced: true, Manifest: state.Rec{Size: 5, Mtime: 100}, HasManifest: true, ServerHere: true, Server: srv('f', 5, 100)}, base, ActSend},
	}
	for _, c := range cases {
		if got := Decide(c.in, c.s).Action; got != c.want {
			t.Errorf("%s: action %d, want %d", c.name, got, c.want)
		}
	}
}

func TestPollReportsChangesAndBaseline(t *testing.T) {
	entries := []scan.Entry{{Path: "a", Type: 'f', Size: 1, Mtime: 1}}
	fails := 0
	scanFn := func() ([]scan.Entry, error) {
		if fails > 0 {
			fails--
			return nil, errTest
		}
		return entries, nil
	}
	clk := newFakeClock()
	p := &Poll{Interval: time.Second, Scan: scanFn, Clock: clk}
	if err := p.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	entries = []scan.Entry{{Path: "a", Type: 'f', Size: 2, Mtime: 1}, {Path: "b", Type: 'f', Size: 1, Mtime: 1}}
	clk.Advance(time.Second)
	got := drain(t, p.Events(), 2)
	if got[0].Path != "a" || got[0].Kind != Write || got[1].Path != "b" || got[1].Kind != Create {
		t.Fatalf("events = %+v", got)
	}
	entries = nil
	clk.Advance(time.Second)
	if ev := drain(t, p.Events(), 2); ev[0].Kind != Remove {
		t.Fatalf("remove events = %+v", ev)
	}
}

func TestHubTapConsumesEvents(t *testing.T) {
	src := newScriptSource(Event{Path: "keep"}, Event{Path: "probe"})
	h := NewHub(src)
	h.SetTap(func(ev Event) bool { return ev.Path == "probe" })
	if err := h.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	got := drain(t, h.Events(), 1)
	if got[0].Path != "keep" {
		t.Fatalf("got %+v", got)
	}
}
