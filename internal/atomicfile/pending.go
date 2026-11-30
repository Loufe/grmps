package atomicfile

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
)

// Pending is a private temporary file beside its destination that is written
// over time and then published with Commit. Defer Cleanup as soon as
// NewPending succeeds: it removes the temporary name unless publication
// succeeded, so an interrupted or failed writer never leaves its destination
// partially written.
type Pending struct {
	file  privateFile
	path  string
	ops   operations
	state pendingState
}

type pendingState int

const (
	pendingOpen     pendingState = iota
	pendingClosed                // flushed or closed, publication not yet successful
	pendingFinished              // published or cleaned up
)

// NewPending creates an owner-only temporary file in path's directory, so
// publication is a same-directory rename that cannot degrade to a copy.
func NewPending(path string) (*Pending, error) {
	return newPending(filepath.Dir(path), path, filesystem())
}

func newPending(dir, path string, ops operations) (*Pending, error) {
	file, err := ops.temporary(dir)
	if err != nil {
		return nil, fmt.Errorf("create a temporary file for %s: %w", path, err)
	}
	return &Pending{file: file, path: path, ops: ops}, nil
}

// Write appends to the temporary file.
func (p *Pending) Write(data []byte) (int, error) { return p.file.Write(data) }

// Name returns the temporary file's name. It stays readable after a failed
// Commit until Cleanup removes it.
func (p *Pending) Name() string { return p.file.Name() }

// Commit flushes and closes the temporary file, then publishes it at the
// destination without replacing an existing file; an existing destination is
// reported as os.ErrExist. A failed directory flush is reported after the
// destination exists.
func (p *Pending) Commit() error {
	return p.finish(func(partial string) error { return p.ops.publish(partial, p.path, true) })
}

// finish flushes the file and passes its closed temporary name to publish. A
// pending file is published at most once; a failure leaves the temporary file
// for Name and Cleanup.
func (p *Pending) finish(publish func(partial string) error) error {
	if p.state != pendingOpen {
		return fmt.Errorf("publish %s: the pending file was already published or closed", p.path)
	}
	p.state = pendingClosed
	if err := errors.Join(p.file.Sync(), p.file.Close()); err != nil {
		return fmt.Errorf("write %s: %w", p.path, err)
	}
	if err := publish(p.file.Name()); err != nil {
		return err
	}
	p.state = pendingFinished
	// A link publication leaves the temporary name; the destination is
	// already durable, so a failed removal only leaves a private stray file.
	_ = p.ops.remove(p.file.Name())
	return nil
}

// Cleanup closes and removes the temporary file unless it was published. It
// is safe to call more than once and after a successful Commit.
func (p *Pending) Cleanup() error {
	state := p.state
	p.state = pendingFinished
	if state == pendingFinished {
		return nil
	}
	var closeErr error
	if state == pendingOpen {
		closeErr = p.file.Close()
	}
	removeErr := p.ops.remove(p.file.Name())
	if errors.Is(removeErr, fs.ErrNotExist) {
		removeErr = nil
	}
	return errors.Join(closeErr, removeErr)
}
