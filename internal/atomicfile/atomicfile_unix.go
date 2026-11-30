//go:build unix

package atomicfile

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// Open opens state for reading while allowing atomic replacement of its name.
// The caller owns the returned file.
func Open(ctx context.Context, path string) (*os.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return os.Open(path)
}

func syncDirectory(path string) error {
	directory, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(directory.Sync(), directory.Close())
}

func publish(temporary, path string, exclusive bool) error {
	return publishUnix(temporary, path, exclusive, os.Rename, os.Link, renameNoReplace, syncDirectory)
}

func publishUnix(temporary, path string, exclusive bool, rename, link, renameExclusive func(string, string) error, syncDir func(string) error) error {
	var err error
	if exclusive {
		// A link publishes the complete inode without an overwrite race. The
		// caller removes its temporary name after the destination is durable.
		err = link(temporary, path)
		if linkUnsupported(err) {
			// Filesystems without hard links (FAT, exFAT, many network shares)
			// can still move the name without replacing a destination.
			if renameErr := renameExclusive(temporary, path); !errors.Is(renameErr, errors.ErrUnsupported) && !errors.Is(renameErr, syscall.EINVAL) {
				err = renameErr
			}
		}
	} else {
		err = rename(temporary, path)
	}
	if err != nil {
		return err
	}
	return syncDir(filepath.Dir(path))
}

// linkUnsupported reports a filesystem that cannot create hard links.
func linkUnsupported(err error) bool {
	return errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.ENOTSUP) || errors.Is(err, syscall.EOPNOTSUPP) || errors.Is(err, syscall.ENOSYS)
}

// Remove makes deletion durable; a missing destination retains os.ErrNotExist.
func Remove(path string) error {
	if err := os.Remove(path); err != nil {
		return err
	}
	return syncDirectory(filepath.Dir(path))
}

// syncName makes a newly created entry for path durable.
func syncName(path string) error { return syncDirectory(filepath.Dir(path)) }

// MkdirAll creates each missing directory and syncs its parent, which persists
// the new entry. Existing directories are left unsynced.
func MkdirAll(path string, mode os.FileMode) error { return mkdirAll(path, mode, syncDirectory) }

func mkdirAll(path string, mode os.FileMode, syncDir func(string) error) error {
	path, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	var missing []string
	for directory := path; ; {
		info, err := os.Stat(directory)
		if err == nil {
			if !info.IsDir() {
				return &os.PathError{Op: "mkdir", Path: directory, Err: syscall.ENOTDIR}
			}
			break
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		missing = append(missing, directory)
		parent := filepath.Dir(directory)
		if parent == directory {
			break
		}
		directory = parent
	}
	for i := len(missing) - 1; i >= 0; i-- {
		directory := missing[i]
		if err := os.Mkdir(directory, mode); err != nil {
			// Another process created it first and owns its durability.
			if info, statErr := os.Stat(directory); errors.Is(err, os.ErrExist) && statErr == nil && info.IsDir() {
				continue
			}
			return err
		}
		if err := syncDir(filepath.Dir(directory)); err != nil {
			return err
		}
	}
	return nil
}

// syncRootDirectory flushes a root-relative directory's entries.
func syncRootDirectory(root *os.Root, path string) error {
	directory, err := root.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(directory.Sync(), directory.Close())
}
