package atomicfile

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestPublishRetriesUntilBlockingReaderCloses(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := Replace(path, Bytes([]byte("old state"))); err != nil {
		t.Fatal(err)
	}
	// os.Open omits FILE_SHARE_DELETE, as older grmps readers did.
	reader, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	released := make(chan error, 1)
	time.AfterFunc(30*time.Millisecond, func() { released <- reader.Close() })
	writeErr := Replace(path, Bytes([]byte("new state")))
	if err := <-released; err != nil {
		t.Fatal(err)
	}
	if writeErr != nil {
		t.Fatal("transient reader blocked replacement", writeErr)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "new state" {
		t.Fatal(string(data), err)
	}
}

func TestSharingViolationRetriesAreBoundedAndSpecific(t *testing.T) {
	for _, tc := range []struct {
		name     string
		failure  error
		attempts int
	}{
		{"sharing violation", windows.ERROR_SHARING_VIOLATION, 6},
		{"access denied", windows.ERROR_ACCESS_DENIED, 1},
		{"destination exists", windows.ERROR_ALREADY_EXISTS, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			attempts := 0
			err := retrySharingViolation(t.Context(), func() error {
				attempts++
				return tc.failure
			})
			if !errors.Is(err, tc.failure) || attempts != tc.attempts {
				t.Fatalf("retry result %v after %d attempts; want %v after %d", err, attempts, tc.failure, tc.attempts)
			}
		})
	}
}

func TestSharingViolationRetryHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	attempts := 0
	err := retrySharingViolation(ctx, func() error {
		attempts++
		cancel()
		return windows.ERROR_SHARING_VIOLATION
	})
	if !errors.Is(err, context.Canceled) || attempts != 1 {
		t.Fatal("sharing retry ignored cancellation", err, attempts)
	}
}
