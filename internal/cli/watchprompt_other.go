//go:build !windows

package cli

import "sftpx/internal/watch"

// platformAsker: no windows here, so a delete question is never shown and nothing is deleted.
func platformAsker() watch.Asker {
	return noDesktopAsker{}
}
