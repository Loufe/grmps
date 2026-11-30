//go:build unix && !linux && !darwin

package atomicfile

import "errors"

// renameNoReplace has no portable system call on this platform.
func renameNoReplace(string, string) error { return errors.ErrUnsupported }
