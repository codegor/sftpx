//go:build !linux && !windows

package term

import "os"

func open(in, out *os.File, stty string) (*Session, error) {
	return nil, &NoRawError{Reason: "the picker is built for Linux and Windows"}
}
