package proj

import (
	"fmt"
	"time"
)

// victim is one process that killTree ended. created is its creation time on Windows (0 elsewhere): a pid that
// Windows gave to a new process after the kill is not mistaken for a survivor.
type victim struct {
	pid     int
	created uint64
}

// treeOf lists the descendants of pid by the parent pid, children before their parents. A process counts as a child
// only when it was created after its parent: Windows reuses pids, so a parent pid alone can name a stranger whose
// own parent died long ago. created reports false for a process that cannot be read; it and its subtree are skipped.
func treeOf(rows []procRow, pid int, created func(pid int) (uint64, bool)) []victim {
	children := map[int][]int{}
	for _, r := range rows {
		if r.pid != r.ppid {
			children[r.ppid] = append(children[r.ppid], r.pid)
		}
	}
	rootAt, ok := created(pid)
	if !ok {
		return nil
	}
	type node struct {
		pid int
		at  uint64
	}
	var order []victim
	seen := map[int]bool{pid: true}
	queue := []node{{pid, rootAt}}
	for len(queue) > 0 {
		p := queue[0]
		queue = queue[1:]
		for _, c := range children[p.pid] {
			if seen[c] {
				continue
			}
			at, ok := created(c)
			if !ok || at < p.at {
				continue
			}
			seen[c] = true
			order = append(order, victim{pid: c, created: at})
			queue = append(queue, node{c, at})
		}
	}
	for i, j := 0, len(order)-1; i < j; i, j = i+1, j-1 {
		order[i], order[j] = order[j], order[i]
	}
	return order
}

// killAndCheck ends pid and its tree, then waits up to 3 s until every victim is gone. A survivor is an error that
// names it (7.2.1).
func killAndCheck(pid int) error {
	victims := killTree(pid)
	deadline := time.Now().Add(3 * time.Second)
	for {
		var left []victim
		for _, v := range victims {
			if v.alive() {
				left = append(left, v)
			}
		}
		if len(left) == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			if left[0].pid == pid {
				return fmt.Errorf("cannot stop pid %d: it is still running; end it by hand", pid)
			}
			return fmt.Errorf("cannot stop pid %d: %d is still running; end it by hand", pid, left[0].pid)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

type procRow struct {
	pid, ppid, session int
}
