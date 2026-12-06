//go:build windows

package proj

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	jobObjectQuery           = 0x0004
	jobObjectTerminate       = 0x0008
	jobBasicProcessIDList    = 3
	jobPidListMax            = 1024
	processQueryLimitedInfo  = 0x1000
	processTerminateAndQuery = windows.PROCESS_TERMINATE | processQueryLimitedInfo
)

var (
	kernel32                      = windows.NewLazySystemDLL("kernel32.dll")
	procOpenJobObjectW            = kernel32.NewProc("OpenJobObjectW")
	procQueryInformationJobObject = kernel32.NewProc("QueryInformationJobObject")
	procTerminateJobObject        = kernel32.NewProc("TerminateJobObject")
)

// snapshot lists every process with its parent pid (Toolhelp32).
func snapshot() ([]procRow, error) {
	h, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(h)
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	if err := windows.Process32First(h, &e); err != nil {
		return nil, err
	}
	var rows []procRow
	for {
		rows = append(rows, procRow{pid: int(e.ProcessID), ppid: int(e.ParentProcessID)})
		if err := windows.Process32Next(h, &e); err != nil {
			return rows, nil
		}
	}
}

// killTree ends the watch and all its children. The way of 7.2.1: the watch's own job object
// (Local\sftpx-watch-<pid>) when it can be opened, which holds exactly the watch's processes; else the process tree
// by parent pid with the creation-time check.
func killTree(pid int) []victim {
	if vs, ok := killJob(pid); ok {
		return vs
	}
	rows, _ := snapshot()
	tree := treeOf(rows, pid, processCreated)
	for _, v := range tree {
		terminate(v)
	}
	self := victim{pid: pid}
	self.created, _ = processCreated(pid)
	terminate(self)
	return append(tree, self)
}

func killJob(pid int) ([]victim, bool) {
	name, err := windows.UTF16PtrFromString(JobName(pid))
	if err != nil {
		return nil, false
	}
	h, _, _ := procOpenJobObjectW.Call(jobObjectTerminate|jobObjectQuery, 0, uintptr(unsafe.Pointer(name)))
	if h == 0 {
		return nil, false
	}
	job := windows.Handle(h)
	defer windows.CloseHandle(job)
	var vs []victim
	for _, p := range jobPids(job) {
		at, _ := processCreated(p)
		vs = append(vs, victim{pid: p, created: at})
	}
	if r, _, _ := procTerminateJobObject.Call(uintptr(job), 1); r == 0 {
		return nil, false
	}
	return vs, true
}

// jobPids lists the processes in a job (JOBOBJECT_BASIC_PROCESS_ID_LIST).
func jobPids(job windows.Handle) []int {
	buf := make([]uintptr, 2+jobPidListMax)
	r, _, _ := procQueryInformationJobObject.Call(uintptr(job), jobBasicProcessIDList,
		uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf))*unsafe.Sizeof(buf[0]), 0)
	if r == 0 {
		return nil
	}
	// The list header is two DWORDs (assigned, listed), which fill exactly the first ULONG_PTR on 64-bit and the
	// first two on 32-bit.
	head := (*[2]uint32)(unsafe.Pointer(&buf[0]))
	n := int(head[1])
	start := 8 / int(unsafe.Sizeof(buf[0]))
	var pids []int
	for i := 0; i < n && start+i < len(buf); i++ {
		pids = append(pids, int(buf[start+i]))
	}
	return pids
}

// processCreated is the creation time of a live process (100 ns units); false when it cannot be opened.
func processCreated(pid int) (uint64, bool) {
	h, err := windows.OpenProcess(processQueryLimitedInfo, false, uint32(pid))
	if err != nil {
		return 0, false
	}
	defer windows.CloseHandle(h)
	var c, e, k, u windows.Filetime
	if err := windows.GetProcessTimes(h, &c, &e, &k, &u); err != nil {
		return 0, false
	}
	return uint64(c.HighDateTime)<<32 | uint64(c.LowDateTime), true
}

// terminate ends v only when the pid still names the process that was collected (same creation time).
func terminate(v victim) {
	h, err := windows.OpenProcess(processTerminateAndQuery, false, uint32(v.pid))
	if err != nil {
		return
	}
	defer windows.CloseHandle(h)
	if v.created != 0 {
		var c, e, k, u windows.Filetime
		if windows.GetProcessTimes(h, &c, &e, &k, &u) == nil && uint64(c.HighDateTime)<<32|uint64(c.LowDateTime) != v.created {
			return
		}
	}
	windows.TerminateProcess(h, 1)
}

func (v victim) alive() bool {
	h, err := windows.OpenProcess(processQueryLimitedInfo|windows.SYNCHRONIZE, false, uint32(v.pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	if v.created != 0 {
		var c, e, k, u windows.Filetime
		if windows.GetProcessTimes(h, &c, &e, &k, &u) == nil && uint64(c.HighDateTime)<<32|uint64(c.LowDateTime) != v.created {
			return false
		}
	}
	ev, _ := windows.WaitForSingleObject(h, 0)
	return ev == uint32(windows.WAIT_TIMEOUT)
}
