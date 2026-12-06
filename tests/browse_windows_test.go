//go:build windows

package tests

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The pseudo console (ConPTY) calls are not all wrapped by x/sys/windows v0.28.0; they are called by name here.
var (
	conptyKernel               = windows.NewLazySystemDLL("kernel32.dll")
	procCreatePseudoConsole    = conptyKernel.NewProc("CreatePseudoConsole")
	procClosePseudoConsole     = conptyKernel.NewProc("ClosePseudoConsole")
	procInitAttributeList      = conptyKernel.NewProc("InitializeProcThreadAttributeList")
	procUpdateAttribute        = conptyKernel.NewProc("UpdateProcThreadAttribute")
	procDeleteAttributeList    = conptyKernel.NewProc("DeleteProcThreadAttributeList")
	procCreateProcessForConPTY = conptyKernel.NewProc("CreateProcessW")
)

const (
	procThreadAttributePseudoConsole = 0x00020016
	extendedStartupInfoPresent       = 0x00080000
)

// startupInfoEx is STARTUPINFOEXW: the startup info followed by the attribute list pointer.
type startupInfoEx struct {
	StartupInfo   windows.StartupInfo
	AttributeList uintptr
}

// conPTYSession is sftpx.exe running on a pseudo console: input is written to in, output is collected in out.
type conPTYSession struct {
	t       *testing.T
	in      windows.Handle
	process windows.Handle
	pc      uintptr
	mu      sync.Mutex
	out     strings.Builder
}

func (c *conPTYSession) output() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.out.String()
}

// waitFor waits for text in the console output. A picker that ends first is a failure: the run did not reach what
// the test is about.
func (c *conPTYSession) waitFor(want string) {
	c.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !strings.Contains(c.output(), want) {
		if ev, _ := windows.WaitForSingleObject(c.process, 0); ev == 0 {
			var code uint32
			windows.GetExitCodeProcess(c.process, &code)
			time.Sleep(100 * time.Millisecond)
			c.t.Fatalf("the picker ended with exit %d before %q appeared; output:\n%q", code, want, c.output())
		}
		if time.Now().After(deadline) {
			c.t.Fatalf("timed out waiting for %q; output so far:\n%q", want, c.output())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (c *conPTYSession) write(text string) {
	c.t.Helper()
	var n uint32
	if err := windows.WriteFile(c.in, []byte(text), &n, nil); err != nil {
		c.t.Fatalf("write to the console: %v", err)
	}
}

// wait returns the exit code of the picker, and closes the pseudo console.
func (c *conPTYSession) wait() uint32 {
	c.t.Helper()
	if ev, _ := windows.WaitForSingleObject(c.process, 15000); ev != 0 {
		windows.TerminateProcess(c.process, 1)
		c.t.Fatal("the picker did not end")
	}
	var code uint32
	windows.GetExitCodeProcess(c.process, &code)
	windows.CloseHandle(c.process)
	procClosePseudoConsole.Call(c.pc)
	time.Sleep(200 * time.Millisecond)
	return code
}

// startConPTY starts exe with args in dir, attached to a new pseudo console of 100x30.
func startConPTY(t *testing.T, exe, dir string, args ...string) *conPTYSession {
	t.Helper()
	if err := procCreatePseudoConsole.Find(); err != nil {
		t.Skipf("no pseudo console (Windows 10 1809 or later is needed): %v", err)
	}
	var inRead, inWrite, outRead, outWrite windows.Handle
	if err := windows.CreatePipe(&inRead, &inWrite, nil, 0); err != nil {
		t.Fatal(err)
	}
	if err := windows.CreatePipe(&outRead, &outWrite, nil, 0); err != nil {
		t.Fatal(err)
	}
	size := uintptr(100) | uintptr(30)<<16
	var pc uintptr
	if hr, _, _ := procCreatePseudoConsole.Call(size, uintptr(inRead), uintptr(outWrite), 0, uintptr(unsafe.Pointer(&pc))); hr != 0 {
		t.Fatalf("CreatePseudoConsole: HRESULT %#x", hr)
	}
	windows.CloseHandle(inRead)
	windows.CloseHandle(outWrite)

	var attrSize uintptr
	procInitAttributeList.Call(0, 1, 0, uintptr(unsafe.Pointer(&attrSize)))
	attrs := make([]byte, attrSize)
	if r, _, err := procInitAttributeList.Call(uintptr(unsafe.Pointer(&attrs[0])), 1, 0, uintptr(unsafe.Pointer(&attrSize))); r == 0 {
		t.Fatalf("InitializeProcThreadAttributeList: %v", err)
	}
	if r, _, err := procUpdateAttribute.Call(uintptr(unsafe.Pointer(&attrs[0])), 0, procThreadAttributePseudoConsole,
		pc, unsafe.Sizeof(pc), 0, 0); r == 0 {
		t.Fatalf("UpdateProcThreadAttribute: %v", err)
	}
	defer procDeleteAttributeList.Call(uintptr(unsafe.Pointer(&attrs[0])))

	si := startupInfoEx{AttributeList: uintptr(unsafe.Pointer(&attrs[0]))}
	si.StartupInfo.Cb = uint32(unsafe.Sizeof(si))
	// Without this flag the child inherits the redirected standard handles of the test process, as it is when the
	// test binary runs under another program; with it and no handles the child takes the pseudo console.
	si.StartupInfo.Flags |= windows.STARTF_USESTDHANDLES
	var pi windows.ProcessInformation
	cmdLine := windows.StringToUTF16Ptr(`"` + exe + `" ` + strings.Join(args, " "))
	dirPtr := windows.StringToUTF16Ptr(dir)
	r, _, err := procCreateProcessForConPTY.Call(0, uintptr(unsafe.Pointer(cmdLine)), 0, 0, 0,
		extendedStartupInfoPresent, 0, uintptr(unsafe.Pointer(dirPtr)),
		uintptr(unsafe.Pointer(&si)), uintptr(unsafe.Pointer(&pi)))
	if r == 0 {
		t.Fatalf("CreateProcessW: %v", err)
	}
	c := &conPTYSession{t: t, in: inWrite, process: pi.Process, pc: pc}
	windows.CloseHandle(pi.Thread)
	go func() {
		buf := make([]byte, 4096)
		for {
			var n uint32
			if err := windows.ReadFile(outRead, buf, &n, nil); err != nil || n == 0 {
				return
			}
			c.mu.Lock()
			c.out.Write(buf[:n])
			c.mu.Unlock()
		}
	}()
	return c
}

func TestWindowsBrowseConPty(t *testing.T) {
	s := fixtureF(t)
	t.Setenv("USERPROFILE", s.home)
	t.Setenv("HOME", s.home)
	t.Setenv("SFTPX_FAKE_REMOTE", "1")

	c := startConPTY(t, binPath, s.proj, "browse")
	c.waitFor("download this folder")
	c.waitFor("\x1b[?1049h")
	c.waitFor("README.md")
	c.write("\x1b[B")
	c.waitFor("> app/")
	c.write("/app")
	c.waitFor("filter: app_")
	c.write("\x1b")
	time.Sleep(300 * time.Millisecond)
	c.write("q")
	if code := c.wait(); code != 0 {
		t.Fatalf("q: exit %d", code)
	}
	if !strings.Contains(c.output(), "\x1b[?1049l") {
		t.Error("the alternate screen was not left")
	}
}

func TestWindowsBrowseConPtyChooseAndAnswerNo(t *testing.T) {
	s := fixtureF(t)
	t.Setenv("USERPROFILE", s.home)
	t.Setenv("HOME", s.home)
	t.Setenv("SFTPX_FAKE_REMOTE", "1")

	c := startConPTY(t, binPath, s.proj, "browse")
	c.waitFor("download this folder")
	c.waitFor("README.md")
	c.write("d")
	c.waitFor("[y/N]")
	c.write("n\r")
	if code := c.wait(); code != 0 {
		t.Fatalf("answer n: exit %d", code)
	}
	if !strings.Contains(c.output(), "cancelled, nothing was changed") {
		t.Errorf("no cancel line: %q", c.output())
	}
}

func TestWindowsBrowseConPtyChooseAndAnswerYes(t *testing.T) {
	s := fixtureF(t)
	t.Setenv("USERPROFILE", s.home)
	t.Setenv("HOME", s.home)
	t.Setenv("SFTPX_FAKE_REMOTE", "1")

	c := startConPTY(t, binPath, s.proj, "browse")
	c.waitFor("download this folder")
	c.waitFor("README.md")
	c.write("d")
	c.waitFor("[y/N]")
	c.write("y\r")
	if code := c.wait(); code != 0 {
		t.Fatalf("answer y: exit %d; output:\n%q", code, c.output())
	}
	if strings.Contains(c.output(), "needs confirmation") {
		t.Errorf("a real console was not taken for a terminal: %q", c.output())
	}
	if data, err := os.ReadFile(filepath.Join(s.proj, "aaa", "x.txt")); err != nil || string(data) != "x" {
		t.Errorf("the chosen folder did not arrive: %q %v", data, err)
	}
}
