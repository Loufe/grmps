package lock

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

func openLockHandle(path string, create bool) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	disposition := uint32(windows.OPEN_EXISTING)
	if create {
		disposition = windows.OPEN_ALWAYS
	}
	// Open the reparse point itself so a malicious link cannot redirect lock
	// ownership or metadata writes to a different file. Denying delete sharing
	// also keeps the held sentinel from being replaced through another handle.
	handle, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, disposition, windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open lock", Path: path, Err: err}
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil || info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		_ = windows.CloseHandle(handle)
		if err == nil {
			err = errors.New("lock must not be a reparse point")
		}
		return nil, &os.PathError{Op: "open lock", Path: path, Err: err}
	}
	return os.NewFile(uintptr(handle), path), nil
}

// Lock a sentinel byte at 4 GiB, beyond the owner metadata. Windows locks deny
// reads through other handles, so locking byte zero prevents status inspection.
const lockByteOffsetHigh = 1

func tryFileLock(file *os.File) (bool, error) {
	// Lock a fixed byte range without blocking so lock controls cancellation
	// and deadlines. Windows permits locks past the end of an empty file.
	err := windows.LockFileEx(windows.Handle(file.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{OffsetHigh: lockByteOffsetHigh})
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return false, nil
	}
	return err == nil, err
}

func unlockFile(file *os.File) {
	_ = windows.UnlockFileEx(windows.Handle(file.Fd()), 0, 1, 0, &windows.Overlapped{OffsetHigh: lockByteOffsetHigh})
}
