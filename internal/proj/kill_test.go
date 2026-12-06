package proj

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestTreeOfSkipsAReusedParentPid(t *testing.T) {
	rows := []procRow{{pid: 10, ppid: 1}, {pid: 11, ppid: 10}, {pid: 12, ppid: 11}, {pid: 13, ppid: 10}, {pid: 14, ppid: 13},
		{pid: 15, ppid: 10}, {pid: 16, ppid: 15}, {pid: 20, ppid: 1}}
	born := map[int]uint64{10: 100, 11: 200, 12: 300, 13: 50, 14: 60, 16: 400, 20: 500}
	created := func(pid int) (uint64, bool) {
		at, ok := born[pid]
		return at, ok
	}
	var got []int
	for _, v := range treeOf(rows, 10, created) {
		got = append(got, v.pid)
	}
	if !slices.Equal(got, []int{12, 11}) {
		t.Fatalf("tree of 10 = %v, want [12 11]: 13 was born before 10 (its parent pid was reused), 15 cannot be read", got)
	}
	if v := treeOf(rows, 99, created); v != nil {
		t.Fatalf("an unreadable root has no tree: %v", v)
	}
}

// TestMain lets the test binary play the processes of the kill tests: a "parent" that starts a "child" and prints
// its pid, and a plain "sleep".
func TestMain(m *testing.M) {
	switch os.Getenv("SFTPX_PROJ_HELPER") {
	case "parent":
		if os.Getenv("SFTPX_PROJ_HELPER_JOB") == "1" {
			if err := AdoptOwnJob(); err != nil {
				fmt.Println("job:", err)
				os.Exit(3)
			}
		}
		child := exec.Command(os.Args[0], "-test.run=^$")
		child.Env = append(os.Environ(), "SFTPX_PROJ_HELPER=sleep")
		child.SysProcAttr = ownGroupAttr()
		if err := child.Start(); err != nil {
			fmt.Println("child:", err)
			os.Exit(3)
		}
		fmt.Println(child.Process.Pid)
		time.Sleep(time.Minute)
		os.Exit(0)
	case "sleep":
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// startTree runs a helper parent with its child and returns both pids.
func startTree(t *testing.T, env ...string) (*exec.Cmd, int) {
	t.Helper()
	return startTreeAs(t, os.Args[0], env...)
}

func startTreeAs(t *testing.T, exe string, env ...string) (*exec.Cmd, int) {
	t.Helper()
	cmd := exec.Command(exe, "-test.run=^$")
	cmd.Env = append(append(os.Environ(), "SFTPX_PROJ_HELPER=parent"), env...)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(out).ReadString('\n')
	child, cerr := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || cerr != nil {
		cmd.Process.Kill()
		t.Fatalf("helper said %q: %v %v", line, err, cerr)
	}
	t.Cleanup(func() {
		cmd.Process.Kill()
		if p, err := os.FindProcess(child); err == nil {
			p.Kill()
		}
	})
	return cmd, child
}

func startSleeper(t *testing.T) *exec.Cmd {
	t.Helper()
	return startSleeperAs(t, os.Args[0])
}

func startSleeperAs(t *testing.T, exe string) *exec.Cmd {
	t.Helper()
	return startSleeperIn(t, exe, "")
}

func startSleeperIn(t *testing.T, exe, dir string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(exe, "-test.run=^$")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "SFTPX_PROJ_HELPER=sleep")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	return cmd
}

func assertTreeGone(t *testing.T, parent *exec.Cmd, child int) {
	t.Helper()
	done := make(chan struct{})
	go func() { parent.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the parent still runs")
	}
	deadline := time.Now().Add(5 * time.Second)
	for (victim{pid: child}).alive() {
		if time.Now().After(deadline) {
			t.Fatalf("the child %d still runs: an orphan", child)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestKillTreeEndsTheChildInItsOwnGroup(t *testing.T) {
	sibling := startSleeper(t)
	parent, child := startTree(t)
	if err := killAndCheck(parent.Process.Pid); err != nil {
		t.Fatal(err)
	}
	assertTreeGone(t, parent, child)
	if !(victim{pid: sibling.Process.Pid}).alive() {
		t.Fatal("a process outside the tree was killed")
	}
}
