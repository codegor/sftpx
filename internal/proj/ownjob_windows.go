//go:build windows

package proj

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ownJob keeps the only handle of the watch's job for the life of the process: when the watch dies for any reason,
// the job closes and Windows ends every child in it (part 4, 7.2.1).
var ownJob windows.Handle

// AdoptOwnJob moves this process into a named job with KILL_ON_JOB_CLOSE. The children started later (ssh, bash)
// join that job, so they do not depend on the job of the terminal that started the watch.
func AdoptOwnJob() error {
	name, err := windows.UTF16PtrFromString(JobName(os.Getpid()))
	if err != nil {
		return err
	}
	job, err := windows.CreateJobObject(nil, name)
	if err != nil {
		return err
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err == nil {
		err = windows.AssignProcessToJobObject(job, windows.CurrentProcess())
	}
	if err != nil {
		windows.CloseHandle(job)
		return err
	}
	ownJob = job
	return nil
}
