package proj

import (
	"os"
	"time"

	"sftpx/internal/state"
)

// Stop outcomes.
const (
	OutcomeNotRunning = "not running"
	OutcomeStale      = "stale"
	OutcomeStopped    = "stopped"
	OutcomeKilled     = "killed"
)

// StopResult is what stop tells about one project.
type StopResult struct {
	Root    string
	PID     int
	Outcome string
	Pending int
	Err     error
}

// StopOptions: Grace is the time the watch gets to end (5 s); Slow is called once when the wait goes on for 2 s;
// Killing is called just before a watch that did not end in time is killed.
type StopOptions struct {
	Grace   time.Duration
	Slow    func()
	Killing func(pid int)
}

// StopMany asks every watch in roots to stop at once, then waits for all of them within one grace time, and kills
// the ones that are still there (section 7.2 steps 3 and 5).
func StopMany(roots []string, o StopOptions) []StopResult {
	if o.Grace == 0 {
		o.Grace = 5 * time.Second
	}
	results := make([]StopResult, len(roots))
	for i, root := range roots {
		results[i] = requestStop(root)
	}
	began := time.Now()
	deadline := began.Add(o.Grace)
	slowShown := false
	for i := range results {
		r := &results[i]
		if r.Outcome != "" || r.Err != nil {
			continue
		}
		for !stopped(r.Root, r.PID) && time.Now().Before(deadline) {
			if !slowShown && o.Slow != nil && time.Since(began) >= 2*time.Second {
				o.Slow()
				slowShown = true
			}
			time.Sleep(100 * time.Millisecond)
		}
		if !isWatch(r.Root, r.PID) {
			removeDeadLock(r.Root, r.PID)
			r.Outcome = OutcomeStopped
			continue
		}
		if stopped(r.Root, r.PID) {
			r.Outcome = OutcomeStopped
			continue
		}
		killed, err := killWatch(r.Root, r.PID, o.Killing)
		r.Err = err
		r.Outcome = OutcomeStopped
		if killed {
			r.Outcome = OutcomeKilled
		}
	}
	return results
}

// Stop stops the watch of one folder (StopMany with one folder).
func Stop(root string, o StopOptions) StopResult {
	return StopMany([]string{root}, o)[0]
}

// requestStop writes the stop request of a live watch. A lock whose pid is dead, or is now another program, is
// removed as stale; no lock is "not running".
func requestStop(root string) StopResult {
	r := StopResult{Root: root}
	pid, ok := state.ReadLock(root)
	if !ok {
		r.Outcome = OutcomeNotRunning
		return r
	}
	r.PID = pid
	if !isWatch(root, pid) {
		removeDeadLock(root, pid)
		r.Outcome = OutcomeStale
		return r
	}
	if ws, err := state.ReadWatchState(root); err == nil {
		r.Pending = ws.Pending
	}
	if err := state.RequestStop(root); err != nil {
		r.Err = err
	}
	return r
}

// stopped is true when the lock folder is gone and the pid has ended.
func stopped(root string, pid int) bool {
	if _, err := os.Stat(state.LockPath(root, "")); err == nil {
		return false
	}
	return pid == 0 || !state.PidAlive(pid) || zombie(pid)
}

// killWatch ends a watch that did not stop in time, with its children. It acts only while the lock still names pid
// and pid is still that watch (isWatch); killed is false when it did not act.
func killWatch(root string, pid int, killing func(pid int)) (killed bool, err error) {
	if held, ok := state.ReadLock(root); !ok || held != pid || !isWatch(root, pid) {
		return false, nil
	}
	if killing != nil {
		killing(pid)
	}
	if err := killAndCheck(pid); err != nil {
		return true, err
	}
	removeDeadLock(root, pid)
	return true, nil
}

// removeDeadLock removes the lock of a watch that has ended; Windows can hold one of its files for a moment after the
// process is gone, so it tries a few times.
func removeDeadLock(root string, pid int) {
	alive := func(p int) bool { return isWatch(root, p) }
	for i := 0; i < 5; i++ {
		if _, err := state.RemoveDeadLock(root, pid, alive); err == nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}
