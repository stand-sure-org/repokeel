//go:build unix

package workflow

import (
	"os"
	"syscall"
)

// DefaultOwnerOf extracts the numeric UID owning fi via syscall.Stat_t.
func DefaultOwnerOf(fi os.FileInfo) (uint32, bool) {
	if fi == nil {
		return 0, false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return 0, false
	}
	return st.Uid, true
}
