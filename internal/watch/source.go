// Package watch turns file system changes into batched, decided uploads for the watch command.
package watch

import "context"

type Kind uint8

const (
	Unknown Kind = iota
	Create
	Write
	Remove
	Rename
)

// Event is one raw change report. Path is relative to the project root with "/" separators.
// Kind is a hint: the engine reads the disk, so a wrong or missing Kind costs nothing.
type Event struct {
	Path     string
	Kind     Kind
	Overflow bool
}

// Source reports changes. Contract: it never blocks the operating system API, sends Overflow after any loss,
// and delivers events inside .sftpx/ (the engine filters them).
type Source interface {
	Start(ctx context.Context) error
	Events() <-chan Event
	Errors() <-chan SourceError
	Mode() string
	Close() error
}

type SourceError struct {
	Mode string
	Err  error
}

// Tap sees every raw event before the filter; returning true consumes it (part 4's probe).
type Tap func(Event) (consumed bool)
