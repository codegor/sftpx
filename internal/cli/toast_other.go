//go:build !windows

package cli

// platformToaster shows nothing: outside Windows there is no toast (SPEC 15.8). The log, status and terminal carry
// the same events.
func platformToaster(func(string)) toaster { return toaster{} }
