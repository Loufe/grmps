// Package stagedfile keeps a private temporary copy of a checked local file
// for the workflows that send it.
package stagedfile

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/resource"
)

// Snapshot owns a private temporary copy. All request attempts read this
// copy, so replacing the source file after checking it cannot change an upload.
// Close releases the snapshot; callers close it after the entire workflow.
type Snapshot struct {
	file     *os.File
	original resource.MediaOriginal
	closed   bool
}

func (s *Snapshot) Original() resource.MediaOriginal { return s.original }

func (s *Snapshot) Close() error {
	s.closed = true
	return s.file.Close()
}

// Section returns a bounded random-access reader over the checked bytes.
func (s *Snapshot) Section() *io.SectionReader {
	return io.NewSectionReader(s.file, 0, s.original.Bytes)
}

// OpenBody returns the checked bytes for one request attempt, or os.ErrClosed
// once the snapshot is closed, before any request is sent.
func (s *Snapshot) OpenBody() (io.ReadCloser, error) {
	if s.closed {
		return nil, os.ErrClosed
	}
	return io.NopCloser(s.Section()), nil
}

// SnapshotFile copies and hashes the original before it is sent. A nonempty
// expected digest binds the copy to a previously prepared manifest. The private
// temporary file is released on close or process exit, including on
// cancellation/errors. Unix unlinks it immediately; Windows denies other opens.
func SnapshotFile(ctx context.Context, path string, expected fileinput.FileDigest, stagingDirectory string) (*Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if stagingDirectory == "" {
		stagingDirectory = os.TempDir()
	}
	file, err := createMediaSnapshot(stagingDirectory)
	if err != nil {
		return nil, err
	}
	original, err := resource.InspectMedia(ctx, path, file)
	if err == nil && expected.SHA256 != "" && expected != original.FileDigest {
		err = fault.StaleReview(fmt.Errorf("media file %s changed since preparation", path))
	}
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	return &Snapshot{file: file, original: original}, nil
}
