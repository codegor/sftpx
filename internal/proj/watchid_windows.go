//go:build windows

package proj

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

func zombie(int) bool { return false }

func processDir(int) (string, bool) { return "", false }

// runsSftpx: the named job that every watch makes (AdoptOwnJob) exists, or the program file is sftpx.
func runsSftpx(pid int) bool {
	if name, err := windows.UTF16PtrFromString(JobName(pid)); err == nil {
		if h, _, _ := procOpenJobObjectW.Call(jobObjectQuery, 0, uintptr(unsafe.Pointer(name))); h != 0 {
			windows.CloseHandle(windows.Handle(h))
			return true
		}
	}
	h, err := windows.OpenProcess(processQueryLimitedInfo, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err != nil {
		return false
	}
	return sftpxImage(windows.UTF16ToString(buf[:n]))
}
