// Package lock serializes grmps writers across processes with kernel file
// locks and refuses new mutations while a native fence exists.
package lock

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Loufe/grmps/internal/atomicfile"
	"github.com/Loufe/grmps/internal/fault"
)

// DefaultTimeout is the CLI's default maximum wait for another writer.
const DefaultTimeout = 5 * time.Minute

// FencePath names the durable native mutation fence beside a write lock.
// While it exists, Write refuses new mutations.
func FencePath(lockPath string) string { return lockPath + ".native-mutation.json" }

// CheckFence refuses a new mutation while the native fence beside lockPath
// exists.
func CheckFence(lockPath string) error {
	if _, err := os.Stat(FencePath(lockPath)); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return fmt.Errorf("inspect native mutation fence: %w", err)
		}
		return fault.PendingMutation(fmt.Errorf("a native tree mutation may still be active; inspect tree pending status and tree pending release before writing (fence %s)", FencePath(lockPath)))
	}
	return nil
}

// mode selects what a held lock file records and protects.
type mode struct {
	label        string
	publishOwner bool // Record the holder for status inspection.
	checkFence   bool // Refuse new mutations while a native fence exists.
}

var (
	writeMode   = mode{label: "write", publishOwner: true, checkFence: true}
	recoverMode = mode{label: "write", publishOwner: true}
	sessionMode = mode{label: "session update"}
)

// Write takes the machine-wide write lock at path, calling waiting once if
// another process holds it. Concurrent writes make the SQLite-backed server
// fail with HTTP 500 for up to a minute, so writers queue instead.
// A zero timeout tries once without waiting; negative timeouts are invalid.
// The returned release may be called more than once.
func Write(ctx context.Context, path string, owner Owner, timeout time.Duration, waiting func()) (release func(), err error) {
	return lock(ctx, path, owner, timeout, writeMode, waiting)
}

// Recover takes the write lock even while a native fence exists, so its caller
// can inspect or finish that operation; it must not start another mutation.
func Recover(ctx context.Context, path string, owner Owner, timeout time.Duration, waiting func()) (release func(), err error) {
	return lock(ctx, path, owner, timeout, recoverMode, waiting)
}

// Session serializes updates to one account's local credentials using the
// same process-safe lock implementation, independently of the tree write lock.
func Session(ctx context.Context, path string, timeout time.Duration, waiting func()) (func(), error) {
	return lock(ctx, path, Owner{}, timeout, sessionMode, waiting)
}

func lock(ctx context.Context, path string, owner Owner, timeout time.Duration, mode mode, waiting func()) (release func(), err error) {
	operation := mode.label
	if timeout < 0 {
		return nil, errors.New("lock timeout cannot be negative")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := atomicfile.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create %s lock directory: %w", operation, err)
	}
	file, err := openLockFile(path, true)
	if err != nil {
		return nil, fmt.Errorf("open %s lock: %w", operation, err)
	}
	// Lock handles hold no unsynced data (publishOwner syncs), so Close errors
	// cannot change the lock outcome and are discarded.
	deadline := time.Now().Add(timeout)
	for {
		if err := ctx.Err(); err != nil {
			_ = file.Close()
			return nil, err
		}
		locked, err := tryFileLock(file)
		if err != nil {
			_ = file.Close()
			return nil, fmt.Errorf("take %s lock %s: %w", operation, path, err)
		}
		if locked {
			return acquiredLock(file, path, owner, mode)
		}
		if timeout == 0 {
			_ = file.Close()
			if mode != writeMode {
				return nil, fault.Conflict(fmt.Errorf("another grmps %s holds %s", operation, path))
			}
			return nil, fault.Conflict(fmt.Errorf("another grmps write holds %s; --lock-timeout=0 does not wait; nothing was written", path))
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			_ = file.Close()
			return nil, fault.Conflict(fmt.Errorf("waited %s for another grmps %s at %s; nothing was written: %w", timeout, operation, path, context.DeadlineExceeded))
		}
		if waiting != nil {
			waiting()
			waiting = nil
		}
		timer := time.NewTimer(min(100*time.Millisecond, remaining))
		select {
		case <-ctx.Done():
			timer.Stop()
			_ = file.Close()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

// acquiredLock finishes checks and owner publication while the kernel lock is
// held. Every failure releases that lock and closes its handle.
func acquiredLock(file *os.File, path string, owner Owner, mode mode) (func(), error) {
	if err := prepareLock(file, path, owner, mode); err != nil {
		unlockFile(file)
		_ = file.Close()
		return nil, err
	}
	// Release is idempotent: later calls never touch a reused handle.
	var once sync.Once
	return func() {
		once.Do(func() {
			if mode.publishOwner {
				_ = file.Truncate(0)
			}
			unlockFile(file)
			_ = file.Close()
		})
	}, nil
}

func prepareLock(file *os.File, path string, owner Owner, mode mode) error {
	if mode.checkFence {
		if err := CheckFence(path); err != nil {
			return err
		}
	}
	if mode.publishOwner {
		if err := publishOwner(file, owner); err != nil {
			return fmt.Errorf("record %s owner: %w", mode.label, err)
		}
	}
	return nil
}

// Opening the handle without following links precedes every lock or metadata
// probe. In particular, publishing owner metadata must never truncate a link's
// target before discovering that the pathname was unsafe.
func openLockFile(path string, create bool) (*os.File, error) {
	file, err := openLockHandle(path, create)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = file.Close()
		if err == nil {
			err = errors.New("lock must be a regular file, not a symlink or device")
		}
		return nil, &os.PathError{Op: "open lock", Path: path, Err: err}
	}
	return file, nil
}
