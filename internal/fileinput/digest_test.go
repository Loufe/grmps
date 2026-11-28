package fileinput

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestDigestRejectsNonregularFilesAndCancellation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty.txt")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	digest, err := Digest(t.Context(), path)
	if err != nil || digest.Bytes != 0 || digest.SHA256 != "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" {
		t.Fatal(digest, err)
	}
	if _, err := Digest(t.Context(), filepath.Dir(path)); err == nil {
		t.Fatal("directory was hashed as an original")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Digest(ctx, path); !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled file inspection continued", err)
	}
}
