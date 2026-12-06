//go:build !windows

package proj

// AdoptOwnJob has no effect outside Windows: a process group and session already end the children (7.2.1).
func AdoptOwnJob() error { return nil }
