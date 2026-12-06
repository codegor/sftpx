package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"sftpx/internal/proj"
)

func logRootWith(t *testing.T, content []byte) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".sftpx"), 0o755); err != nil {
		t.Fatal(err)
	}
	if content != nil {
		if err := os.WriteFile(proj.LogPath(root), content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func appendLog(t *testing.T, root, text string) {
	t.Helper()
	f, err := os.OpenFile(proj.LogPath(root), os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
}

func logEnv() (*env, *bytes.Buffer, *bytes.Buffer) {
	var out, errb bytes.Buffer
	return &env{stdin: strings.NewReader(""), stdout: &out, stderr: &errb}, &out, &errb
}

func TestShowLogTailCases(t *testing.T) {
	five := []byte("1\n2\n3\n4\n5\n")
	cases := []struct {
		name    string
		content []byte
		n       int
		all     bool
		want    string
	}{
		{"last two of five", five, 2, false, "4\n5\n"},
		{"zero lines", five, 0, false, ""},
		{"more lines than the file has", five, 20, false, "1\n2\n3\n4\n5\n"},
		{"all ignores n", five, 1, true, "1\n2\n3\n4\n5\n"},
		{"empty file", []byte{}, 20, false, ""},
		{"no final newline: the partial line waits", []byte("a\nb"), 5, false, "a\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := logRootWith(t, c.content)
			e, out, errb := logEnv()
			code, err := e.showLog(root, c.n, c.all, false)
			if code != 0 || err != nil || out.String() != c.want || errb.Len() != 0 {
				t.Fatalf("code %d err %v stdout %q stderr %q; want stdout %q", code, err, out.String(), errb.String(), c.want)
			}
		})
	}
}

func TestShowLogLongAndCRLFLines(t *testing.T) {
	long := strings.Repeat("a", 1<<20)
	root := logRootWith(t, []byte(long+"\n"))
	e, out, _ := logEnv()
	if code, err := e.showLog(root, 1, false, false); code != 0 || err != nil || out.String() != long+"\n" {
		t.Fatalf("a 1 MB line: code %d err %v, %d bytes out", code, err, out.Len())
	}
	root = logRootWith(t, []byte("x\r\ny\r\n"))
	e, out, _ = logEnv()
	if code, _ := e.showLog(root, 5, false, false); code != 0 {
		t.Fatalf("CRLF: code %d", code)
	}
	if strings.Count(out.String(), "x") != 1 || strings.Count(out.String(), "y") != 1 {
		t.Fatalf("CRLF lines: %q", out.String())
	}
}

func TestShowLogMissingFileNotesAndExitsZero(t *testing.T) {
	root := logRootWith(t, nil)
	e, out, errb := logEnv()
	code, err := e.showLog(root, 20, false, false)
	if code != 0 || err != nil || out.Len() != 0 || !strings.Contains(errb.String(), logNoLogLine) {
		t.Fatalf("code %d err %v stdout %q stderr %q", code, err, out.String(), errb.String())
	}
}

// lineStop is a stdout that fails once it gets the end marker: a closed pipe, which ends follow (as Ctrl+C does).
type lineStop struct {
	mu  sync.Mutex
	buf bytes.Buffer
	end string
}

func (w *lineStop) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf.Write(p)
	if bytes.Contains(p, []byte(w.end)) {
		return 0, errors.New("pipe closed")
	}
	return len(p), nil
}

func (w *lineStop) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

// TestShowLogFollowPrintsGrowth: follow prints the last lines, then the lines appended later, and ends when the
// reader goes away. No watch runs, so it also says so once.
func TestShowLogFollowPrintsGrowth(t *testing.T) {
	root := logRootWith(t, []byte("one\ntwo\n"))
	out := &lineStop{end: "END"}
	var errb bytes.Buffer
	e := &env{stdin: strings.NewReader(""), stdout: out, stderr: &errb}
	done := make(chan int, 1)
	go func() {
		code, _ := e.showLog(root, 1, false, true)
		done <- code
	}()
	deadline := time.Now().Add(20 * time.Second)
	for !strings.Contains(out.String(), "two\n") {
		if time.Now().After(deadline) {
			t.Fatalf("follow did not print the last line first: %q", out.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	appendLog(t, root, "three\nEND\n")
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("follow exit %d", code)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("follow did not end when the reader went away")
	}
	got := out.String()
	if strings.Contains(got, "one") || !strings.Contains(got, "three\n") {
		t.Fatalf("follow printed %q", got)
	}
	if !strings.Contains(errb.String(), logStopLine) {
		t.Fatalf("no stop note while no watch runs: %q", errb.String())
	}
}

func TestFollowChunkJoinsAPartialLineAcrossReads(t *testing.T) {
	root := logRootWith(t, []byte("one\npa"))
	path := proj.LogPath(root)
	lines, rest, next, err := followChunk(path, 0, nil)
	if err != nil || len(lines) != 1 || lines[0] != "one" || string(rest) != "pa" {
		t.Fatalf("first read: lines %q rest %q err %v", lines, rest, err)
	}
	appendLog(t, root, "rt\n")
	lines, rest, _, err = followChunk(path, next, rest)
	if err != nil || len(lines) != 1 || lines[0] != "part" || len(rest) != 0 {
		t.Fatalf("second read: lines %q rest %q err %v", lines, rest, err)
	}
}

func TestFollowChunkDropsThePartialLineOfARotatedFile(t *testing.T) {
	root := logRootWith(t, []byte("one\npartial"))
	path := proj.LogPath(root)
	_, rest, next, err := followChunk(path, 0, nil)
	if err != nil || string(rest) != "partial" {
		t.Fatalf("before rotation: rest %q err %v", rest, err)
	}
	if err := os.WriteFile(path, []byte("new1\nnew2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	lines, rest, _, err := followChunk(path, next, rest)
	if err != nil || len(lines) != 2 || lines[0] != "new1" || lines[1] != "new2" || len(rest) != 0 {
		t.Fatalf("after rotation: lines %q rest %q err %v", lines, rest, err)
	}
}

func TestFollowChunkWaitsForTheLateFile(t *testing.T) {
	root := t.TempDir()
	path := proj.LogPath(root)
	_, rest, next, err := followChunk(path, 0, []byte("pa"))
	if err == nil || string(rest) != "pa" || next != 0 {
		t.Fatalf("missing file: rest %q next %d err %v", rest, next, err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".sftpx"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("rt\nnext\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	lines, rest, _, err := followChunk(path, next, rest)
	if err != nil || len(lines) != 2 || lines[0] != "part" || lines[1] != "next" || len(rest) != 0 {
		t.Fatalf("late file: lines %q rest %q err %v", lines, rest, err)
	}
}
