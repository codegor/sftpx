package browse

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"sftpx/internal/term"
)

var ErrInputClosed = errors.New("the terminal input was closed")

const listTimeout = 60 * time.Second

type Deps struct {
	Keys       term.KeyReader
	Screen     term.Screen
	Lister     Lister
	Remote     string
	Start      string
	ConfigFile string
	Now        func() time.Time
	Sync       bool
	Hint       string
	ASCII      bool
}

type Result struct {
	Choice   *Choice
	Leftover []byte
}

type listResult struct {
	dir      string
	d        Dir
	err      error
	panicked bool
	panicVal any
}

type inflight struct {
	cancel context.CancelFunc
	ch     chan listResult
	done   chan struct{}
}

// Run shows the picker until the user quits or chooses. It always leaves the screen before it returns, and it
// waits for a running listing to end first, so no goroutine still reads the connection afterwards.
func Run(ctx context.Context, d Deps) (res Result, err error) {
	m := New(d.Remote, d.Now)
	m.SetConfigFile(d.ConfigFile)
	m.SetHint(d.Hint)
	m.SetASCII(d.ASCII)
	var act *inflight
	cancelActive := func() {
		if act != nil {
			act.cancel()
			<-act.done
			act = nil
		}
	}
	defer func() {
		cancelActive()
		d.Screen.Leave()
		if l, ok := d.Keys.(interface{ Leftover() []byte }); ok {
			res.Leftover = l.Leftover()
		}
	}()

	startList := func(dir string) {
		cancelActive()
		lctx, cancel := context.WithTimeout(ctx, listTimeout)
		a := &inflight{cancel: cancel, ch: make(chan listResult, 1), done: make(chan struct{})}
		act = a
		run := func() {
			defer close(a.done)
			defer cancel()
			r := listResult{dir: dir}
			func() {
				defer func() {
					if p := recover(); p != nil {
						r.panicked, r.panicVal = true, p
					}
				}()
				r.d, r.err = d.Lister.List(lctx, dir)
			}()
			if r.err != nil && errors.Is(lctx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
				r.err = &DirErr{Kind: "failed", Text: fmt.Sprintf("the server did not answer in %d s", int(listTimeout/time.Second))}
			}
			a.ch <- r
		}
		if d.Sync {
			run()
		} else {
			go run()
		}
	}

	takeResult := func() []Cmd {
		if act == nil {
			return nil
		}
		select {
		case r := <-act.ch:
			<-act.done
			act = nil
			if r.panicked {
				panic(r.panicVal)
			}
			return m.Loaded(r.dir, r.d, r.err)
		default:
			return nil
		}
	}

	exec := func(cmds []Cmd) bool {
		for _, c := range cmds {
			switch c.Op {
			case "list":
				startList(c.Dir)
			case "cancel":
				cancelActive()
			case "quit", "choose":
				return true
			}
		}
		return false
	}

	d.Screen.Enter()
	exec(m.Start(d.Start))
	last := ""
	for {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		if exec(takeResult()) {
			break
		}
		cols, rows := d.Screen.Size()
		frame := m.Frame(cols, rows)
		if key := fmt.Sprintf("%dx%d\n%s", cols, rows, frameKey(frame)); key != last {
			d.Screen.Draw(frame)
			last = key
		}
		k, kerr := d.Keys.Next(100 * time.Millisecond)
		if kerr != nil {
			if errors.Is(kerr, io.EOF) {
				return res, ErrInputClosed
			}
			return res, kerr
		}
		var cmds []Cmd
		if k.Kind == term.KeyNone {
			cmds = m.Tick()
		} else {
			cmds = m.Key(k)
		}
		if exec(cmds) {
			break
		}
	}
	res.Choice = m.Choice()
	return res, m.Err()
}

func frameKey(lines []term.Line) string {
	var b strings.Builder
	for _, l := range lines {
		b.WriteString(l.Text)
		b.WriteByte(byte('0' + l.Style))
		b.WriteByte('\n')
	}
	return b.String()
}
