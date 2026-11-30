//go:build unix

package stagedfile

import "os"

func createMediaSnapshot(directory string) (*os.File, error) {
	file, err := os.CreateTemp(directory, "grmps-media-*")
	if err != nil {
		return nil, err
	}
	if err := os.Remove(file.Name()); err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}
