package transport

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	dialLimit = 30 * time.Second
	byeWait   = 2 * time.Second
)

type ConnEvents struct {
	OnClosed func(err error)
}

// Conn is a Remote that keeps one ssh process (running ServeScript) for all its requests.
type Conn struct {
	rem Remote
	ev  ConnEvents

	mu     sync.Mutex // one request at a time
	nextID int
	pmu    sync.Mutex // guards p and closed
	p      *proc
	closed bool
}

type request struct {
	id     int
	stdout io.Writer
	stderr io.Writer
	text   capBuffer
	done   chan int
	big    bool
	// progress gets the PROG counts of a RunProgress request; it runs on the reader goroutine.
	progress func(records int)
}

// proc is one running ServeScript. Its three standard streams are OS pipes handed to the process directly
// (no copying goroutines), so a dead process ends Remote.Run at once even when an orphaned child still holds a pipe.
type proc struct {
	cancel    context.CancelFunc
	in        *os.File
	inR       *os.File
	hello     chan struct{}
	helloOnce sync.Once
	dead      chan struct{}
	err       *Error
	user      string
	pid       int

	mu     sync.Mutex
	cur    *request
	errOut syncCap
}

func NewConn(rem Remote, ev ConnEvents) *Conn {
	return &Conn{rem: rem, ev: ev}
}

func (c *Conn) Describe() string { return c.rem.Describe() }
func (c *Conn) Path() string     { return c.rem.Path() }
func (c *Conn) SSHPath() string  { return c.rem.SSHPath() }

func (c *Conn) current() *proc {
	c.pmu.Lock()
	defer c.pmu.Unlock()
	return c.p
}

func (c *Conn) Alive() bool {
	p := c.current()
	return p != nil && p.alive()
}

func (c *Conn) User() string {
	if p := c.current(); p != nil {
		return p.user
	}
	return ""
}

func (c *Conn) ServerPID() int {
	if p := c.current(); p != nil {
		return p.pid
	}
	return 0
}

// Dial starts the process if none runs and waits for its HELLO. ctx bounds only that wait.
func (c *Conn) Dial(ctx context.Context) error {
	c.pmu.Lock()
	p := c.p
	if p == nil || !p.alive() {
		p = c.startLocked()
	}
	c.pmu.Unlock()
	select {
	case <-p.hello:
		return nil
	case <-p.dead:
		return p.exitError()
	case <-ctx.Done():
		p.kill()
		return ctx.Err()
	}
}

func (c *Conn) startLocked() *proc {
	procCtx, cancel := context.WithCancel(context.Background())
	inR, inW, err1 := os.Pipe()
	outR, outW, err2 := os.Pipe()
	errR, errW, err3 := os.Pipe()
	p := &proc{cancel: cancel, in: inW, inR: inR, hello: make(chan struct{}), dead: make(chan struct{})}
	c.p = p
	if err := errors.Join(err1, err2, err3); err != nil {
		c.finish(p, err)
		return p
	}
	rw := &RecordWriter{OnRecord: p.onRecord, OnText: p.onText}
	go func() {
		io.Copy(rw, outR)
		rw.Flush()
		outR.Close()
	}()
	go func() {
		io.Copy(&p.errOut, errR)
		errR.Close()
	}()
	go func() {
		err := c.rem.Run(procCtx, ServeScript(), inR, outW, errW)
		inR.Close()
		outW.Close()
		errW.Close()
		c.finish(p, err)
	}()
	return p
}

func (c *Conn) finish(p *proc, err error) {
	ce := connErr(err)
	if d := firstLine(plainText(p.errOut.String())); d != "" {
		ce.Detail = d
	}
	p.mu.Lock()
	p.err = ce
	p.mu.Unlock()
	p.cancel()
	p.in.Close()
	close(p.dead)
	c.pmu.Lock()
	closing := c.closed
	c.pmu.Unlock()
	if c.ev.OnClosed != nil {
		if closing {
			c.ev.OnClosed(nil)
		} else {
			c.ev.OnClosed(ce)
		}
	}
}

// connErr turns the end of the process into the *Error that Run returns for a lost connection.
func connErr(err error) *Error {
	var te *Error
	if errors.As(err, &te) {
		return te
	}
	detail := "connection closed"
	if err != nil {
		detail = err.Error()
	}
	return &Error{What: "connection", Detail: detail, ExitCode: -1}
}

func (p *proc) alive() bool {
	select {
	case <-p.dead:
		return false
	default:
		return true
	}
}

// kill ends the process; the pipe to it is closed by finish once the process is gone.
func (p *proc) kill() {
	p.cancel()
}

func (p *proc) exitError() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.err
}

func (p *proc) setCur(r *request) {
	p.mu.Lock()
	p.cur = r
	p.mu.Unlock()
}

func (p *proc) currentReq() *request {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cur
}

func (p *proc) onRecord(r Record) {
	if r.Kind == "HELLO" {
		if len(r.Fields) == 2 {
			p.user = r.Fields[0]
			p.pid, _ = strconv.Atoi(r.Fields[1])
			p.helloOnce.Do(func() { close(p.hello) })
		}
		return
	}
	req := p.currentReq()
	if req == nil {
		return
	}
	id := strconv.Itoa(req.id)
	switch r.Kind {
	case "OUT":
		if len(r.Fields) == 2 && r.Fields[0] == id {
			if b, err := base64.StdEncoding.DecodeString(r.Fields[1]); err == nil {
				req.stdout.Write(b)
			}
		}
	case "PROG":
		if len(r.Fields) == 2 && r.Fields[0] == id && req.progress != nil {
			if n, err := strconv.Atoi(strings.TrimSpace(r.Fields[1])); err == nil {
				req.progress(n)
			}
		}
	case "OUTBIG":
		if len(r.Fields) == 1 && r.Fields[0] == id {
			req.big = true
		}
	case "DONE":
		if len(r.Fields) == 2 && r.Fields[0] == id {
			rc, _ := strconv.Atoi(r.Fields[1])
			select {
			case req.done <- rc:
			default:
			}
		}
	default:
		req.stderr.Write(EncodeRecord(r))
	}
}

func (p *proc) onText(s string) {
	req := p.currentReq()
	if req == nil {
		return
	}
	req.text.Write([]byte(s))
	req.stderr.Write([]byte(s))
}

func (c *Conn) Run(ctx context.Context, script string, stdin io.Reader, stdout, stderr io.Writer) error {
	return c.RunProgress(ctx, script, stdin, stdout, stderr, nil)
}

// RunProgress is Run for a script that may run long: while it runs, progress gets the number of NUL-ended records
// it has written to stdout so far, about once a second and only when the number grew. stdout itself arrives only
// after the script ends, in parts of 256 KiB (ServeScript).
func (c *Conn) RunProgress(ctx context.Context, script string, stdin io.Reader, stdout, stderr io.Writer, progress func(records int)) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	dctx, cancel := context.WithTimeout(ctx, dialLimit)
	err := c.Dial(dctx)
	cancel()
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	p := c.current()
	c.nextID++
	req := &request{id: c.nextID, stdout: stdout, stderr: stderr, done: make(chan int, 1), progress: progress}
	p.setCur(req)
	defer p.setCur(nil)
	stop := context.AfterFunc(ctx, p.kill)
	defer stop()

	if err := p.send(req.id, progress != nil, script, stdin); err != nil {
		<-p.dead
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return p.exitError()
	}
	select {
	case rc := <-req.done:
		if req.big {
			return errors.New("the script wrote more than 64 MiB to stdout; not supported on the long-lived connection")
		}
		if rc == 0 {
			return nil
		}
		detail := firstLine(plainText(req.text.String()))
		if detail == "" {
			detail = fmt.Sprintf("exit code %d", rc)
		}
		return &Error{What: "remote script", Detail: detail, ExitCode: rc}
	case <-p.dead:
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return p.exitError()
	}
}

func (p *proc) send(id int, withProgress bool, script string, stdin io.Reader) error {
	head := fmt.Sprintf("RUN %d", id)
	if withProgress {
		head += " P"
	}
	if _, err := io.WriteString(p.in, head+"\x00"); err != nil {
		return err
	}
	if err := writeChunks(p.in, strings.NewReader(script)); err != nil {
		return err
	}
	return writeChunks(p.in, stdin)
}

// Close ends the process: BYE when it is idle, a kill when a request is running or BYE is not answered in 2 s.
func (c *Conn) Close() error {
	c.pmu.Lock()
	p := c.p
	c.closed = true
	c.pmu.Unlock()
	if p == nil || !p.alive() {
		return nil
	}
	if p.currentReq() == nil {
		go p.in.Write([]byte("BYE\x00"))
		select {
		case <-p.dead:
			return nil
		case <-time.After(byeWait):
		}
	}
	p.kill()
	<-p.dead
	return nil
}

// syncCap is the first 8 KB of the process stderr, safe to read while the copy goroutine writes.
type syncCap struct {
	mu  sync.Mutex
	buf capBuffer
}

func (s *syncCap) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *syncCap) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}
