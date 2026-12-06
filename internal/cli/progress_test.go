package cli

import (
	"bytes"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"sftpx/internal/xfer"
)

type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time { return c.t }

func testProgress(out *bytes.Buffer, dir xfer.Direction, tty, stream bool, files int, total int64, clk *fakeClock) *progress {
	return &progress{out: out, errw: out, dir: dir, tty: tty, stream: stream, files: files, total: total,
		stopCh: make(chan struct{}), now: clk.now, lastEvent: clk.t}
}

func TestProgressPercentIsCappedUntilServerConfirms(t *testing.T) {
	clk := &fakeClock{t: time.Unix(1000, 0)}
	p := testProgress(&bytes.Buffer{}, xfer.Up, true, false, 3, 300, clk)
	p.moved = 300
	if got := p.lineText(); !strings.Contains(got, "[ 99%]") {
		t.Errorf("all bytes written but not confirmed: %q", got)
	}
	p.finished = true
	if got := p.lineText(); !strings.Contains(got, "[100%]") {
		t.Errorf("finished: %q", got)
	}
}

func TestProgressStreamModeHasNoPercent(t *testing.T) {
	clk := &fakeClock{t: time.Unix(1000, 0)}
	p := testProgress(&bytes.Buffer{}, xfer.Up, true, true, 120, 0, clk)
	p.done = 2
	p.moved = 1400000
	p.last = "big.bin"
	got := p.lineText()
	if strings.Contains(got, "%") || !strings.HasPrefix(got, "uploading 2/120") {
		t.Errorf("stream line %q", got)
	}
}

func TestProgressLineFitsSeventyNineColumns(t *testing.T) {
	clk := &fakeClock{t: time.Unix(1000, 0)}
	p := testProgress(&bytes.Buffer{}, xfer.Down, true, false, 1, 10, clk)
	p.last = strings.Repeat("long/", 40) + "file.bin"
	got := p.lineText()
	if n := utf8.RuneCountInString(got); n != progressWidth {
		t.Errorf("%d columns, want %d: %q", n, progressWidth, got)
	}
	if !strings.Contains(got, "…") || !strings.HasSuffix(got, "file.bin") {
		t.Errorf("shortened line %q must keep the end of the name", got)
	}
}

func TestProgressLineIsPaddedOverALongerPreviousLine(t *testing.T) {
	clk := &fakeClock{t: time.Unix(1000, 0)}
	var buf bytes.Buffer
	p := testProgress(&buf, xfer.Down, true, false, 2, 100, clk)
	p.last = "a-long-name-" + strings.Repeat("n", 40) + ".bin"
	p.drawLocked(true)
	p.last = "s.txt"
	p.drawLocked(true)
	parts := strings.Split(buf.String(), "\r")
	if len(parts) != 3 {
		t.Fatalf("redraws %q", buf.String())
	}
	first, second := utf8.RuneCountInString(parts[1]), utf8.RuneCountInString(parts[2])
	if second != first {
		t.Errorf("second draw is %d columns, first %d: the old text would stay visible", second, first)
	}
	if !strings.Contains(parts[2], "s.txt") {
		t.Errorf("second draw %q", parts[2])
	}
}

func TestProgressRedrawIsThrottled(t *testing.T) {
	clk := &fakeClock{t: time.Unix(1000, 0)}
	var buf bytes.Buffer
	p := testProgress(&buf, xfer.Up, true, false, 1, 100, clk)
	p.bytes(10)
	p.bytes(10)
	if n := strings.Count(buf.String(), "\r"); n != 1 {
		t.Errorf("%d redraws at the same instant, want 1", n)
	}
	clk.t = clk.t.Add(progressInterval)
	p.bytes(10)
	if n := strings.Count(buf.String(), "\r"); n != 2 {
		t.Errorf("%d redraws after one interval, want 2", n)
	}
}

func TestProgressPipeWritesOneLinePerFile(t *testing.T) {
	clk := &fakeClock{t: time.Unix(1000, 0)}
	var buf bytes.Buffer
	p := testProgress(&buf, xfer.Down, false, false, 2, 10, clk)
	p.bytes(3)
	p.file("a.txt", 3)
	p.file("dir/b.txt", 7)
	want := "got a.txt  " + humanSize(3) + "\ngot dir/b.txt  " + humanSize(7) + "\n"
	if buf.String() != want {
		t.Errorf("pipe output %q, want %q", buf.String(), want)
	}
	if strings.Contains(buf.String(), "\r") {
		t.Errorf("pipe output has a carriage return: %q", buf.String())
	}
}

func TestProgressHeartbeatEvery30SecondsWithFakeClock(t *testing.T) {
	clk := &fakeClock{t: time.Unix(1000, 0)}
	var buf bytes.Buffer
	p := testProgress(&buf, xfer.Up, false, false, 2, 10, clk)
	p.bytes(5)

	clk.t = clk.t.Add(29 * time.Second)
	p.heartbeat(clk.now())
	if buf.Len() != 0 {
		t.Fatalf("heartbeat after 29 s: %q", buf.String())
	}

	clk.t = clk.t.Add(2 * time.Second)
	p.heartbeat(clk.now())
	want := "... still working: " + humanSize(5) + " so far\n"
	if buf.String() != want {
		t.Fatalf("heartbeat after 31 s: %q, want %q", buf.String(), want)
	}

	clk.t = clk.t.Add(time.Second)
	p.heartbeat(clk.now())
	if buf.String() != want {
		t.Errorf("second heartbeat one second later: %q", buf.String())
	}

	p.finish()
	clk.t = clk.t.Add(time.Minute)
	p.heartbeat(clk.now())
	if buf.String() != want {
		t.Errorf("heartbeat after the transfer ended: %q", buf.String())
	}
}
