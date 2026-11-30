// Package atomicfile publishes private state only after its bytes and namespace
// changes have been flushed. Callers must treat a publication error as uncertain:
// the destination may already contain the new state.
package atomicfile

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

type privateFile interface {
	io.Writer
	Sync() error
	Close() error
	Name() string
}

type operations struct {
	temporary func(string) (privateFile, error)
	publish   func(string, string, bool) error
	remove    func(string) error
}

func filesystem() operations {
	return operations{
		temporary: createPrivateTemporary,
		publish:   publish,
		remove:    os.Remove,
	}
}

// Create streams fill into a private temporary file beside path and, once it
// is complete and flushed, publishes it without replacing an existing file; an
// existing destination is reported as os.ErrExist. The destination never
// shows partial output: a failed fill or flush leaves no file.
func Create(path string, fill func(io.Writer) error) error {
	return create(path, fill, true, filesystem())
}

// Replace streams fill into a private temporary file beside path and, once it
// is complete and flushed, atomically replaces path. A failed fill or flush
// leaves any existing file unchanged.
func Replace(path string, fill func(io.Writer) error) error {
	return create(path, fill, false, filesystem())
}

// Bytes fills a file with data.
func Bytes(data []byte) func(io.Writer) error {
	return func(w io.Writer) error {
		n, err := w.Write(data)
		if err == nil && n != len(data) {
			err = io.ErrShortWrite
		}
		return err
	}
}

// JSON fills a file with value encoded by json.Marshal and a trailing newline.
func JSON(value any) func(io.Writer) error {
	return func(w io.Writer) error {
		body, err := json.Marshal(value)
		if err != nil {
			return err
		}
		return Bytes(append(body, '\n'))(w)
	}
}

// Claim creates path as a new owner-only file, failing with os.ErrExist when
// it already exists, and only then streams fill directly into it. Use it when
// the destination must be reserved before fill does any work: an existing
// output is refused before a command sends any request, and the result of an
// irreversible remote effect, such as a one-time download or credential, has
// a destination before it is requested. Otherwise use Create. Unlike Create,
// the destination is visible while being filled. It is removed when fill or
// the file flush fails. A failed directory flush is reported after the
// complete file exists.
func Claim(path string, fill func(io.Writer) error) error {
	f, err := createPrivateFile(path)
	if err != nil {
		return fmt.Errorf("create %s: %w", path, err)
	}
	if err := fill(f); err != nil {
		// The incomplete file is discarded, so only the fill error matters.
		_ = f.Close()
		_ = os.Remove(path)
		return err
	}
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		_ = os.Remove(path)
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := syncName(path); err != nil {
		return fmt.Errorf("flush the directory entry for %s: %w", path, err)
	}
	return nil
}

func create(path string, fill func(io.Writer) error, exclusive bool, ops operations) error {
	return prepare(filepath.Dir(path), path, fill, func(partial string) error { return ops.publish(partial, path, exclusive) }, ops)
}

// prepare fills a pending file in dir, then passes its flushed, closed name to
// publish. The temporary name is removed on every return.
func prepare(dir, path string, fill func(io.Writer) error, publish func(partial string) error, ops operations) error {
	pending, err := newPending(dir, path, ops)
	if err != nil {
		return err
	}
	err = fill(pending)
	if err == nil {
		err = pending.finish(publish)
	}
	if cleanupErr := pending.Cleanup(); cleanupErr != nil {
		return errors.Join(err, cleanupErr)
	}
	return err
}

// maxNameAttempts bounds CreateUnique against a name sequence that repeats.
const maxNameAttempts = 1000

// CreateUnique streams fill into a private temporary file in dir and publishes it
// only after check accepts the flushed, closed file. Publication never replaces
// an existing file: it takes the first unused name(attempt), counting from zero,
// and returns that path. An interrupted or rejected file is never published.
func CreateUnique(dir string, name func(attempt int) string, fill func(io.Writer) error, check func(partial string) error) (string, error) {
	return createUnique(dir, name, fill, check, filesystem())
}

func createUnique(dir string, name func(int) string, fill func(io.Writer) error, check func(string) error, ops operations) (string, error) {
	var published string
	err := prepare(dir, filepath.Join(dir, name(0)), fill, func(partial string) error {
		if err := check(partial); err != nil {
			return err
		}
		var err error
		for attempt := range maxNameAttempts {
			published = filepath.Join(dir, name(attempt))
			if err = ops.publish(partial, published, true); !errors.Is(err, os.ErrExist) {
				break
			}
		}
		if err != nil {
			return fmt.Errorf("publish %s: %w", published, err)
		}
		return nil
	}, ops)
	if err != nil {
		return "", err
	}
	return published, nil
}
