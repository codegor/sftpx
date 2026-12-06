//go:build !linux && !windows

package watch

import (
	"context"
	"fmt"
	"runtime"
)

type unsupportedSource struct{}

// NewNativeSource on this system only reports that poll is needed.
func NewNativeSource(root string, skip func(rel string, isDir bool) bool) Source {
	return unsupportedSource{}
}

func (unsupportedSource) Start(context.Context) error {
	return fmt.Errorf("native events are not supported on %s: set \"watch.mode\": \"poll\" in .sftpx/config.json", runtime.GOOS)
}

func (unsupportedSource) Events() <-chan Event { return nil }

func (unsupportedSource) Errors() <-chan SourceError { return nil }

func (unsupportedSource) Mode() string { return "events" }

func (unsupportedSource) Close() error { return nil }
