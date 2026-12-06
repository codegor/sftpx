//go:build !windows

package proj

import "os"

// OpenShared opens a file for reading. On Windows the variant grants FILE_SHARE_DELETE; here plain os.Open is enough.
func OpenShared(path string) (*os.File, error) {
	return os.Open(path)
}
