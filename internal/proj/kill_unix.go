//go:build !windows

package proj

import (
	"syscall"

	"sftpx/internal/state"
)

// victims returns the processes that belong to pid: its descendants by parent chain, and when pid leads its session
// (a background watch), every member of that session. Children come before their parents.
func victims(rows []procRow, pid int) []int {
	children := map[int][]int{}
	for _, r := range rows {
		children[r.ppid] = append(children[r.ppid], r.pid)
	}
	var order []int
	seen := map[int]bool{pid: true}
	queue := []int{pid}
	for len(queue) > 0 {
		p := queue[0]
		queue = queue[1:]
		for _, c := range children[p] {
			if !seen[c] {
				seen[c] = true
				order = append(order, c)
				queue = append(queue, c)
			}
		}
	}
	for _, r := range rows {
		if r.session == pid && pid > 0 && !seen[r.pid] {
			seen[r.pid] = true
			order = append(order, r.pid)
		}
	}
	for i, j := 0, len(order)-1; i < j; i, j = i+1, j-1 {
		order[i], order[j] = order[j], order[i]
	}
	return order
}

// killTree ends pid, its descendants and its session: SIGKILL to every victim, children first, then pid. The
// snapshot is repeated up to 3 times, because a child may fork while it is being killed.
func killTree(pid int) []victim {
	seen := map[int]bool{}
	var all []victim
	for round := 0; round < 3; round++ {
		rows, err := snapshot()
		if err != nil {
			break
		}
		list := victims(rows, pid)
		if len(list) == 0 {
			break
		}
		for _, v := range list {
			syscall.Kill(v, syscall.SIGKILL)
			if !seen[v] {
				seen[v] = true
				all = append(all, victim{pid: v})
			}
		}
	}
	syscall.Kill(pid, syscall.SIGKILL)
	return append(all, victim{pid: pid})
}

func (v victim) alive() bool {
	return state.PidAlive(v.pid) && !zombie(v.pid)
}
