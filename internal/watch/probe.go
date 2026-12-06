package watch

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"sftpx/internal/clock"
)

// probeRel is the file the health probe creates and removes. The Hub tap takes its events out of the engine's feed.
const probeRel = ".sftpx/probe"

// ProbeIO creates and removes the probe file. It is the seam that the tests replace.
type ProbeIO interface {
	Create() error
	Remove() error
}

// OSProbe writes the probe file below Root.
type OSProbe struct{ Root string }

func (p OSProbe) path() string { return filepath.Join(p.Root, filepath.FromSlash(probeRel)) }

// Create removes a leftover probe first, then creates the empty file.
func (p OSProbe) Create() error {
	os.Remove(p.path())
	if err := os.MkdirAll(filepath.Dir(p.path()), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(p.path(), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	return f.Close()
}

// Remove deletes the probe file; a file that is already gone is not an error.
func (p OSProbe) Remove() error {
	err := os.Remove(p.path())
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// runProbe creates the probe file and waits, at most step for each, for its create and its delete event on events.
// note names the failure ("" means the probe passed). inconclusive is set when the file cannot be made or removed
// at all: that says nothing about the event source. The file is removed on every path.
func runProbe(ctx context.Context, clk clock.Clock, io ProbeIO, events <-chan Event, step time.Duration) (note string, inconclusive error) {
	drainEvents(events)
	if err := io.Create(); err != nil {
		return "", err
	}
	removed := false
	defer func() {
		if !removed {
			io.Remove()
		}
	}()
	if !awaitEvent(ctx, clk, events, step, probeEvent(Create, Write)) {
		return fmt.Sprintf("probe: no create event in %s", stepText(step)), nil
	}
	if err := io.Remove(); err != nil {
		return "", err
	}
	removed = true
	if !awaitEvent(ctx, clk, events, step, probeEvent(Remove, Rename)) {
		return fmt.Sprintf("probe: no delete event in %s", stepText(step)), nil
	}
	return "", nil
}

func probeEvent(kinds ...Kind) func(Event) bool {
	return func(ev Event) bool {
		if ev.Path != probeRel {
			return false
		}
		for _, k := range kinds {
			if ev.Kind == k {
				return true
			}
		}
		return false
	}
}

// awaitEvent reads events until want matches (true) or step passes, the channel closes or ctx ends (false).
func awaitEvent(ctx context.Context, clk clock.Clock, events <-chan Event, step time.Duration, want func(Event) bool) bool {
	t := clk.NewTimer(step)
	defer t.Stop()
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				return false
			}
			if want(ev) {
				return true
			}
		case <-t.C:
			return false
		case <-ctx.Done():
			return false
		}
	}
}

func drainEvents(events <-chan Event) {
	for {
		select {
		case <-events:
		default:
			return
		}
	}
}

// stepText words a probe step for the log: "5 s", or "300 ms" in tests that shorten it.
func stepText(d time.Duration) string {
	if d%time.Second == 0 {
		return fmt.Sprintf("%d s", d/time.Second)
	}
	return fmt.Sprintf("%d ms", d/time.Millisecond)
}
