//go:build unix

package fileinput

import (
	"context"
	"os"

	"golang.org/x/sys/unix"
)

func openFile(ctx context.Context, path string) (*os.File, error) {
	// A path can change between Stat and Open. Nonblocking open prevents a
	// replacement FIFO from hanging before the descriptor can be validated.
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(fd), path), nil
}
