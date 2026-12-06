package transport

import (
	"bytes"
	"context"
	"io"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func fakeConn(t *testing.T, onClosed func(error)) *Conn {
	t.Helper()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not found")
	}
	rem := &fake{host: "h", root: t.TempDir(), bash: bash}
	return NewConn(rem, ConnEvents{OnClosed: onClosed})
}

func TestConnOneProcessForAllRequests(t *testing.T) {
	c := fakeConn(t, nil)
	defer c.Close()
	var a, b bytes.Buffer
	if err := c.Run(context.Background(), `echo "$PPID"`, nil, &a, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Run(context.Background(), `echo "$PPID"`, nil, &b, nil); err != nil {
		t.Fatal(err)
	}
	if a.String() == "" || a.String() != b.String() {
		t.Fatalf("parent pids differ: %q %q", a.String(), b.String())
	}
	if c.ServerPID() == 0 {
		t.Fatal("no server pid from HELLO")
	}
}

func TestConnStdinAndStdoutIntact(t *testing.T) {
	old := chunkSize
	chunkSize = 7
	defer func() { chunkSize = old }()
	c := fakeConn(t, nil)
	defer c.Close()
	in := strings.Repeat("a\x00b\n", 100)
	var out bytes.Buffer
	if err := c.Run(context.Background(), `cat`, strings.NewReader(in), &out, nil); err != nil {
		t.Fatal(err)
	}
	if out.String() != in {
		t.Fatalf("stdout mismatch: %d bytes, want %d", out.Len(), len(in))
	}
}

type writeLog struct {
	bytes.Buffer
	writes int
}

func (w *writeLog) Write(p []byte) (int, error) {
	w.writes++
	return w.Buffer.Write(p)
}

func TestConnProgressWhileTheScriptRuns(t *testing.T) {
	c := fakeConn(t, nil)
	defer c.Close()
	var out writeLog
	var seen []int
	outAtFirst := -1
	script := `printf 'a\0b\0'; sleep 1.5; printf 'c\0'; sleep 1.5`
	err := c.RunProgress(context.Background(), script, nil, &out, nil, func(n int) {
		if outAtFirst < 0 {
			outAtFirst = out.Len()
		}
		seen = append(seen, n)
	})
	if err != nil {
		t.Fatal(err)
	}
	if out.String() != "a\x00b\x00c\x00" {
		t.Fatalf("stdout = %q", out.String())
	}
	if len(seen) < 2 || seen[0] != 2 || seen[len(seen)-1] != 3 || outAtFirst != 0 {
		t.Fatalf("progress %v (stdout had %d bytes at the first one); want 2 then 3 while the script runs", seen, outAtFirst)
	}
	var plain bytes.Buffer
	if err := c.Run(context.Background(), `printf 'x\0'; sleep 1.2`, nil, &plain, nil); err != nil || plain.String() != "x\x00" {
		t.Fatalf("a request without progress: %q %v", plain.String(), err)
	}
}

func TestConnLargeStdoutComesInParts(t *testing.T) {
	c := fakeConn(t, nil)
	defer c.Close()
	var out writeLog
	if err := c.Run(context.Background(), `head -c 600000 /dev/zero | tr '\0' 'z'`, nil, &out, nil); err != nil {
		t.Fatal(err)
	}
	if out.Len() != 600000 || strings.Trim(out.String(), "z") != "" {
		t.Fatalf("stdout has %d bytes, want 600000 z", out.Len())
	}
	if out.writes != 3 {
		t.Fatalf("stdout came in %d parts, want 3 of at most 256 KiB", out.writes)
	}
}

func TestConnExitCodeIsError(t *testing.T) {
	c := fakeConn(t, nil)
	defer c.Close()
	err := c.Run(context.Background(), `echo "bad thing" >&2; exit 3`, nil, io.Discard, io.Discard)
	te, ok := err.(*Error)
	if !ok || te.ExitCode != 3 || te.Detail != "bad thing" {
		t.Fatalf("error = %#v", err)
	}
	if err := c.Run(context.Background(), `echo ok`, nil, io.Discard, nil); err != nil {
		t.Fatalf("connection should still work: %v", err)
	}
}

func TestConnKilledProcessRedials(t *testing.T) {
	closed := make(chan error, 4)
	c := fakeConn(t, func(err error) { closed <- err })
	defer c.Close()
	var first bytes.Buffer
	if err := c.Run(context.Background(), `echo "$PPID"`, nil, &first, nil); err != nil {
		t.Fatal(err)
	}
	err := c.Run(context.Background(), `kill -9 $PPID`, nil, io.Discard, nil)
	if err == nil {
		t.Fatal("expected an error when the process dies")
	}
	select {
	case <-closed:
	case <-time.After(10 * time.Second):
		t.Fatal("OnClosed did not fire")
	}
	var second bytes.Buffer
	if err := c.Run(context.Background(), `echo "$PPID"`, nil, &second, nil); err != nil {
		t.Fatal(err)
	}
	if second.String() == first.String() {
		t.Fatal("process was not redialled")
	}
}

func TestConnCancelKillsAndNextRunWorks(t *testing.T) {
	c := fakeConn(t, nil)
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if err := c.Run(ctx, `sleep 30`, nil, io.Discard, nil); err == nil {
		t.Fatal("cancelled request returned nil")
	}
	if err := c.Run(context.Background(), `echo ok`, nil, io.Discard, nil); err != nil {
		t.Fatalf("next run: %v", err)
	}
}

func TestWriteChunksFraming(t *testing.T) {
	old := chunkSize
	chunkSize = 7
	defer func() { chunkSize = old }()
	var b bytes.Buffer
	if err := writeChunks(&b, strings.NewReader("abcdefghijkl")); err != nil {
		t.Fatal(err)
	}
	if got, want := b.String(), "7\nabcdefg5\nhijkl0\n"; got != want {
		t.Fatalf("frames = %q, want %q", got, want)
	}
	b.Reset()
	writeChunks(&b, nil)
	if b.String() != "0\n" {
		t.Fatalf("empty = %q", b.String())
	}
}

func TestSSHArgsHaveKeepAlive(t *testing.T) {
	s := &sshRemote{host: "srv", user: "alex", port: 2222}
	args := strings.Join(s.args("true"), " ")
	for _, want := range []string{"ServerAliveInterval=15", "ServerAliveCountMax=3", "ConnectTimeout=15", "-p 2222"} {
		if !strings.Contains(args, want) {
			t.Fatalf("args %q lack %q", args, want)
		}
	}
}
