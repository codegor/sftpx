package tests

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// ptyOutput collects what the picker writes to the pseudo terminal.
type ptyOutput struct {
	mu      sync.Mutex
	buf     bytes.Buffer
	pid     int
	slave   *os.File
	readErr error
}

func (o *ptyOutput) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buf.Write(p)
}

func (o *ptyOutput) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buf.String()
}

func (o *ptyOutput) waitFor(t *testing.T, want string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(o.String(), want) {
		if time.Now().After(deadline) {
			state := procState(o.pid)
			if o.slave != nil {
				tio, _ := unix.IoctlGetTermios(int(o.slave.Fd()), unix.TCGETS)
				queued, _ := unix.IoctlGetInt(int(o.slave.Fd()), unix.TIOCINQ)
				outq, _ := unix.IoctlGetInt(int(o.slave.Fd()), unix.TIOCOUTQ)
				state += fmt.Sprintf(" lflag=%#x iflag=%#x queued=%d outq=%d reader=%v", tio.Lflag, tio.Iflag, queued, outq, o.readErr)
			}
			syscall.Kill(o.pid, syscall.SIGQUIT)
			time.Sleep(time.Second)
			all := o.String()
			t.Fatalf("timed out waiting for %q\nprocess: %s\nafter SIGQUIT, the tail of the output:\n%s", want, state, all[max(0, len(all)-6000):])
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func procState(pid int) string {
	var b strings.Builder
	for _, f := range []string{"stat", "wchan"} {
		data, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/" + f)
		b.WriteString(f + "=" + strings.TrimSpace(string(data)) + " ")
	}
	for _, fd := range []string{"0", "1"} {
		link, _ := os.Readlink("/proc/" + strconv.Itoa(pid) + "/fd/" + fd)
		b.WriteString("fd" + fd + "=" + link + " ")
	}
	return b.String()
}

// startPty runs the picker on a new pseudo terminal of 80x24 and returns the master side.
func startPty(t *testing.T, s sandbox, args ...string) (*exec.Cmd, *os.File, *ptyOutput) {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		t.Skipf("no pseudo terminal: %v", err)
	}
	n, err := unix.IoctlGetInt(int(master.Fd()), unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.IoctlSetPointerInt(int(master.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	slave, err := os.OpenFile("/dev/pts/"+strconv.Itoa(n), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { master.Close() })
	if err := unix.IoctlSetWinsize(int(master.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 24, Col: 80}); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(binPath, args...)
	cmd.Dir = s.proj
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "SFTPX_TEST_") && !strings.HasPrefix(kv, "SFTPX_FAKE_REMOTE=") && !strings.HasPrefix(kv, "TERM=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "HOME="+s.home, "USERPROFILE="+s.home, "SFTPX_FAKE_REMOTE=1", "TERM=xterm")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	out := &ptyOutput{}
	go func() {
		_, err := io.Copy(out, master)
		out.mu.Lock()
		out.readErr = err
		out.mu.Unlock()
	}()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	out.pid = cmd.Process.Pid
	out.slave = slave
	t.Cleanup(func() {
		if cmd.Process != nil {
			cmd.Process.Kill()
		}
	})
	return cmd, master, out
}

// waitExit waits for the picker to end and returns its exit code.
func waitExit(t *testing.T, cmd *exec.Cmd) int {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err == nil {
			return 0
		}
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.ExitCode()
		}
		t.Fatal(err)
	case <-time.After(10 * time.Second):
		cmd.Process.Kill()
		t.Fatal("the picker did not end")
	}
	return -1
}

func TestBrowsePtyLinuxFilterThenQuit(t *testing.T) {
	s := fixtureF(t)
	cmd, master, out := startPty(t, s, "browse")
	out.waitFor(t, "download this folder")
	out.waitFor(t, "\x1b[?1049h")
	out.waitFor(t, "README.md")
	master.Write([]byte("/app"))
	out.waitFor(t, "> app/")
	master.Write([]byte("\x1b"))
	time.Sleep(200 * time.Millisecond)
	master.Write([]byte("q"))
	if code := waitExit(t, cmd); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(out.String(), "\x1b[?1049l") {
		t.Error("the alternate screen was not left")
	}
	if _, err := os.Stat(s.proj + "/aaa"); err == nil {
		t.Error("quit downloaded something")
	}
}

func TestBrowsePtyLinuxCtrlCQuits(t *testing.T) {
	s := fixtureF(t)
	cmd, master, out := startPty(t, s, "browse")
	out.waitFor(t, "download this folder")
	master.Write([]byte{0x03})
	if code := waitExit(t, cmd); code != 0 {
		t.Fatalf("Ctrl+C: exit %d", code)
	}
	if !strings.Contains(out.String(), "\x1b[?1049l") {
		t.Error("Ctrl+C did not restore the screen")
	}
}

func TestBrowsePtyLinuxLoneEscQuits(t *testing.T) {
	s := fixtureF(t)
	cmd, master, out := startPty(t, s, "browse")
	out.waitFor(t, "download this folder")
	master.Write([]byte{0x1b})
	if code := waitExit(t, cmd); code != 0 {
		t.Fatalf("lone Esc: exit %d", code)
	}
}

func TestBrowsePtyLinuxSIGTERMRestoresAndExitsOne(t *testing.T) {
	s := fixtureF(t)
	cmd, _, out := startPty(t, s, "browse")
	out.waitFor(t, "download this folder")
	cmd.Process.Signal(syscall.SIGTERM)
	if code := waitExit(t, cmd); code != 1 {
		t.Fatalf("SIGTERM: exit %d, want 1", code)
	}
	if !strings.Contains(out.String(), "\x1b[?1049l") || !strings.Contains(out.String(), "stopped by a signal") {
		t.Errorf("after SIGTERM: %q", out.String())
	}
}

func TestBrowsePtyLinuxSIGHUPRestoresAndExitsOne(t *testing.T) {
	s := fixtureF(t)
	cmd, _, out := startPty(t, s, "browse")
	out.waitFor(t, "download this folder")
	cmd.Process.Signal(syscall.SIGHUP)
	if code := waitExit(t, cmd); code != 1 {
		t.Fatalf("SIGHUP: exit %d, want 1", code)
	}
	if !strings.Contains(out.String(), "stopped by a signal") {
		t.Errorf("after SIGHUP: %q", out.String())
	}
}

// cookedAgain reports whether the terminal of the pty is in line mode with echo, the state a shell expects.
func cookedAgain(t *testing.T, master *os.File) bool {
	t.Helper()
	tio, err := unix.IoctlGetTermios(int(master.Fd()), unix.TCGETS)
	if err != nil {
		t.Fatal(err)
	}
	return tio.Lflag&unix.ICANON != 0 && tio.Lflag&unix.ECHO != 0
}

func TestBrowsePtyLinuxResizeChooseAndAnswerNo(t *testing.T) {
	s := fixtureF(t)
	cmd, master, out := startPty(t, s, "browse")
	out.waitFor(t, "download this folder")
	out.waitFor(t, "README.md")
	if cookedAgain(t, master) {
		t.Error("the picker is open but the terminal is still in line mode with echo")
	}
	if err := unix.IoctlSetWinsize(int(master.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 15, Col: 50}); err != nil {
		t.Fatal(err)
	}
	out.waitFor(t, "SIZE  MARK")
	master.Write([]byte("d"))
	out.waitFor(t, "[y/N]")
	text := out.String()
	question := strings.Index(text, "[y/N]")
	for _, restore := range []string{"\x1b[?25h", "\x1b[?1049l"} {
		if at := strings.LastIndex(text[:question], restore); at < 0 {
			t.Errorf("%q was not written before the question", restore)
		}
	}
	if !cookedAgain(t, master) {
		t.Error("the question is shown but ICANON or ECHO is still off")
	}
	master.Write([]byte("n\n"))
	if code := waitExit(t, cmd); code != 0 {
		t.Fatalf("answer n: exit %d; output:\n%s", code, out.String())
	}
	if !strings.Contains(out.String(), "cancelled, nothing was changed") {
		t.Errorf("no cancel line: %q", out.String())
	}
	if !cookedAgain(t, master) {
		t.Error("after the exit ICANON or ECHO is off")
	}
	if _, err := os.Stat(s.proj + "/aaa"); err == nil {
		t.Error("answer n still downloaded")
	}
}

func TestBrowsePtyLinuxChooseAndAnswerYesDownloads(t *testing.T) {
	s := fixtureF(t)
	cmd, master, out := startPty(t, s, "browse")
	out.waitFor(t, "download this folder")
	out.waitFor(t, "README.md")
	master.Write([]byte("d"))
	out.waitFor(t, "[y/N]")
	master.Write([]byte("y\n"))
	if code := waitExit(t, cmd); code != 0 {
		t.Fatalf("answer y: exit %d; output:\n%s", code, out.String())
	}
	if strings.Contains(out.String(), "needs confirmation") {
		t.Errorf("a real terminal was not taken for a terminal: %q", out.String())
	}
	if data, err := os.ReadFile(s.proj + "/aaa/x.txt"); err != nil || string(data) != "x" {
		t.Errorf("the chosen folder did not arrive: %q %v", data, err)
	}
	if !cookedAgain(t, master) {
		t.Error("after the exit ICANON or ECHO is off")
	}
}
