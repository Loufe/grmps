package atomicfile

import (
	"crypto/rand"
	"path/filepath"
)

// temporaryName is a fresh hidden name for a temporary file in directory.
func temporaryName(directory string) string {
	return filepath.Join(directory, ".grmps-"+rand.Text())
}

func createPrivateTemporary(directory string) (privateFile, error) {
	return createPrivateFile(temporaryName(directory))
}
