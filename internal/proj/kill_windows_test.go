//go:build windows

package proj

import (
	"slices"
	"syscall"
	"testing"
)

func ownGroupAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: createNewProcessGroup}
}

func TestWindowsKillTreeUsesTheWatchJob(t *testing.T) {
	parent, child := startTree(t, "SFTPX_PROJ_HELPER_JOB=1")
	vs, ok := killJob(parent.Process.Pid)
	if !ok {
		t.Fatal("the job of the helper could not be opened")
	}
	var pids []int
	for _, v := range vs {
		pids = append(pids, v.pid)
	}
	if !slices.Contains(pids, parent.Process.Pid) || !slices.Contains(pids, child) {
		t.Fatalf("job members %v, want the parent %d and the child %d", pids, parent.Process.Pid, child)
	}
	assertTreeGone(t, parent, child)
}

func TestWindowsStopKnowsAWatchByItsJob(t *testing.T) {
	parent, child := startTreeAs(t, programCopy(t, "stranger"), "SFTPX_PROJ_HELPER_JOB=1")
	root := projectFolder(t)
	writeLockPID(t, root, parent.Process.Pid)
	if r := Stop(root, quickStop()); r.Err != nil || r.Outcome != OutcomeKilled {
		t.Fatalf("stop of a watch with its job: %+v; want killed", r)
	}
	assertTreeGone(t, parent, child)
}

func TestWindowsKillTreeWithoutJobWalksTheTree(t *testing.T) {
	sibling := startSleeper(t)
	parent, child := startTree(t)
	if _, ok := killJob(parent.Process.Pid); ok {
		t.Fatal("a helper without a job has a job")
	}
	if err := killAndCheck(parent.Process.Pid); err != nil {
		t.Fatal(err)
	}
	assertTreeGone(t, parent, child)
	if !(victim{pid: sibling.Process.Pid}).alive() {
		t.Fatal("a process outside the tree was killed")
	}
}
