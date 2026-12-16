//go:build !unix

package workflow

import "os"

// DefaultOwnerOf fails closed on non-Unix platforms where POSIX UID checks are unavailable.
func DefaultOwnerOf(os.FileInfo) (uint32, bool) {
	return 0, false
}
