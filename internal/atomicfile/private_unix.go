//go:build !windows

package atomicfile

import "os"

// createPrivateFile exclusively creates a new owner-only file for writing.
func createPrivateFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
}
