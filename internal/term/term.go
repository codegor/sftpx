package term

import (
	"errors"
	"fmt"
	"os"
)

var ErrNotTerminal = errors.New("not a terminal")

type NoRawError struct {
	Reason string
}

func (e *NoRawError) Error() string {
	return e.Reason
}

// Session is a terminal in raw mode. Close gives the terminal back; it is safe to call twice.
type Session struct {
	Keys   KeyReader
	Screen Screen
	Close  func()

	// Hint is the first-frame text of a mode that may not deliver single keys (Git Bash); "" elsewhere.
	Hint string

	// ASCII is set when the output cannot show UTF-8 (a console whose code page could not be set).
	ASCII bool
}

// Open puts the terminal of in/out into raw mode and returns the keys and the screen. stty is the path of Git's
// stty for Git Bash ("" means "stty" on PATH); the other systems ignore it. Open does not switch to the alternate
// screen; the caller calls Screen.Enter.
func Open(in, out *os.File, stty string) (*Session, error) {
	return open(in, out, stty)
}

func envSize() (int, int) {
	cols, rows := 80, 24
	fmt.Sscan(os.Getenv("COLUMNS"), &cols)
	fmt.Sscan(os.Getenv("LINES"), &rows)
	return cols, rows
}
