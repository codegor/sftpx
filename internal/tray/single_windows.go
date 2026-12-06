//go:build windows

package tray

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// mutexName is "Local\sftpx-tray" plus the test suffix: one tray per sign-in session.
func mutexName(id string) string {
	return `Local\sftpx-tray` + id
}

// Acquire takes the single-instance mutex. The release function frees it; ErrAlreadyRunning when another tray has it.
func Acquire(id string) (func(), error) {
	name, err := windows.UTF16PtrFromString(mutexName(id))
	if err != nil {
		return nil, err
	}
	h, _, e := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(name)))
	if h == 0 {
		return nil, e
	}
	if errno, ok := e.(windows.Errno); ok && errno == errAlreadyExists {
		procCloseHandle.Call(h)
		return nil, ErrAlreadyRunning
	}
	return func() { procCloseHandle.Call(h) }, nil
}

// Exists reports whether a tray holds the mutex now.
func Exists(id string) bool {
	name, err := windows.UTF16PtrFromString(mutexName(id))
	if err != nil {
		return false
	}
	h, _, _ := procOpenMutexW.Call(synchronize, 0, uintptr(unsafe.Pointer(name)))
	if h == 0 {
		return false
	}
	procCloseHandle.Call(h)
	return true
}
