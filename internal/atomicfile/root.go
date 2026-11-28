package atomicfile

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// ReplaceInRoot streams fill into a private temporary file beside name, flushes
// it and then atomically replaces name. Missing parent directories are created
// and their entries flushed. Every operation resolves inside root, so
// symlinks cannot redirect the write outside it. When fill or the flush fails,
// the temporary file is removed and any existing name is left unchanged.
func ReplaceInRoot(root *os.Root, name string, fill func(io.Writer) error) error {
	if err := mkdirAllInRoot(root, filepath.Dir(name)); err != nil {
		return err
	}
	return create(name, fill, false, rootOperations(root))
}

// rootOperations resolves temporary files, publication and removal inside
// root. Root-relative publication can only replace: os.Root has no
// no-replace rename.
func rootOperations(root *os.Root) operations {
	return operations{
		temporary: func(directory string) (privateFile, error) {
			name := temporaryName(directory)
			file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if err != nil {
				return nil, err
			}
			return rootFile{File: file, name: name}, nil
		},
		publish: func(temporary, name string, exclusive bool) error {
			if exclusive {
				return fmt.Errorf("publish %s without replacing inside a root: %w", name, errors.ErrUnsupported)
			}
			if err := root.Rename(temporary, name); err != nil {
				return err
			}
			return syncRootDirectory(root, filepath.Dir(name))
		},
		remove: root.Remove,
	}
}

// rootFile names a file by its root-relative path, as root operations need.
type rootFile struct {
	*os.File
	name string
}

func (f rootFile) Name() string { return f.name }

// RemoveInRoot removes name inside root and flushes its directory entry.
func RemoveInRoot(root *os.Root, name string) error {
	if err := root.Remove(name); err != nil {
		return err
	}
	return syncRootDirectory(root, filepath.Dir(name))
}

// mkdirAllInRoot creates each missing directory of a root-relative path and
// flushes its parent, which persists the new entry.
func mkdirAllInRoot(root *os.Root, directory string) error {
	if directory == "." {
		return nil
	}
	current := ""
	for part := range strings.SplitSeq(filepath.ToSlash(directory), "/") {
		parent := current
		if parent == "" {
			parent = "."
		}
		current = filepath.Join(current, part)
		err := root.Mkdir(current, 0700)
		if errors.Is(err, fs.ErrExist) {
			info, statErr := root.Stat(current)
			if statErr != nil {
				return statErr
			}
			if !info.IsDir() {
				return fmt.Errorf("%s exists and is not a directory", current)
			}
			continue
		}
		if err != nil {
			return err
		}
		if err := syncRootDirectory(root, parent); err != nil {
			return err
		}
	}
	return nil
}
