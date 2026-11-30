package atomicfile

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows"
)

// Open opens state for reading while allowing atomic replacement of its name.
// The caller owns the returned file.
func Open(ctx context.Context, path string) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	var handle windows.Handle
	err = retryTransient(ctx, func() error {
		var err error
		handle, err = windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
		return err
	})
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(handle), path), nil
}

// Antivirus scanners, indexers and other processes briefly hold files without
// delete sharing, which Windows reports as a sharing violation or, for a rename
// onto the held file, access denied. Retry only those, for at most 310 ms of
// backoff, as Go's own toolchain does (cmd/go/internal/robustio).
func retryTransient(ctx context.Context, action func() error) error {
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := action()
		transient := errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_ACCESS_DENIED)
		if !transient || attempt == 5 {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Millisecond << attempt):
		}
	}
}

// publish moves temporary to path, its sibling. A replacement goes through
// os.Root.Rename, which uses POSIX semantics: MoveFileEx refuses to replace a
// file that is open, even by a reader sharing delete access as Open's are,
// while this leaves open readers the old file. Neither flushes the move.
func publish(temporary, path string, exclusive bool) error {
	move := func() error { return replaceSibling(temporary, path) }
	if exclusive {
		move = func() error { return moveNoReplace(temporary, path) }
	}
	if err := retryTransient(context.Background(), move); err != nil {
		return &os.LinkError{Op: "publish", Old: temporary, New: path, Err: err}
	}
	return nil
}

func replaceSibling(temporary, path string) error {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return err
	}
	return errors.Join(root.Rename(filepath.Base(temporary), filepath.Base(path)), root.Close())
}

func moveNoReplace(temporary, path string) error {
	source, err := windows.UTF16PtrFromString(temporary)
	if err != nil {
		return err
	}
	target, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(source, target, windows.MOVEFILE_WRITE_THROUGH)
}

// Remove first moves the canonical name away, so a crash during cleanup leaves
// at most a private tombstone. Like publication, the move relies on NTFS
// journaling: a power loss shortly after may restore the name.
func Remove(path string) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".grmps-removed-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(file.Name()) }()
	if err := file.Close(); err != nil {
		return err
	}
	if err := publish(path, file.Name(), false); err != nil {
		return err
	}
	return os.Remove(file.Name())
}

// syncName is a no-op: Windows cannot flush directories. Created files rely on
// NTFS metadata journaling, as publication does.
func syncName(string) error { return nil }

func MkdirAll(path string, mode os.FileMode) error {
	path = filepath.Clean(path)
	if info, err := os.Stat(path); err == nil {
		if !info.IsDir() {
			return &os.PathError{Op: "mkdir", Path: path, Err: windows.ERROR_DIRECTORY}
		}
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	parent := filepath.Dir(path)
	if parent == path {
		return &os.PathError{Op: "mkdir", Path: path, Err: os.ErrNotExist}
	}
	if err := MkdirAll(parent, mode); err != nil {
		return err
	}
	temporary, err := os.MkdirTemp(parent, ".grmps-dir-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(temporary) }()
	if err := publish(temporary, path, true); err != nil {
		if info, statErr := os.Stat(path); errors.Is(err, os.ErrExist) && statErr == nil && info.IsDir() {
			return nil
		}
		return err
	}
	return nil
}

// syncRootDirectory is a no-op: Windows cannot flush directories, and
// root-relative renames have no write-through flag.
func syncRootDirectory(*os.Root, string) error { return nil }
