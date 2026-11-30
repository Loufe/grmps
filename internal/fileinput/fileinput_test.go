package fileinput

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"testing"
)

func TestRegularFileInputPreservesBytesAndFollowsSymlinks(t *testing.T) {
	payload := []byte{0, 0xff, '\r', '\n', 0x80}
	path := filepath.Join(t.TempDir(), "input")
	if err := os.WriteFile(path, payload, 0600); err != nil {
		t.Fatal(err)
	}
	paths := []string{path}
	link := path + "-link"
	if err := os.Symlink(path, link); err == nil {
		paths = append(paths, link)
	}
	for _, path := range paths {
		file, err := Open(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		data, readErr := io.ReadAll(file)
		if err := errors.Join(readErr, file.Close()); err != nil || !bytes.Equal(data, payload) {
			t.Fatalf("opened input changed: %x, %v", data, err)
		}
		data, err = Read(t.Context(), path, 1024)
		if err != nil || !bytes.Equal(data, payload) {
			t.Fatalf("read input changed: %x, %v", data, err)
		}
	}
}

func TestRegularFileInputRejectsDirectoriesAndPreservesFilesystemErrors(t *testing.T) {
	directory := t.TempDir()
	if file, err := Open(t.Context(), directory); file != nil || !errors.Is(err, ErrNotRegular) {
		t.Fatal("directory accepted", file, err)
	}
	if data, err := Read(t.Context(), directory, 1024); data != nil || !errors.Is(err, ErrNotRegular) {
		t.Fatal("directory read", data, err)
	}
	if file, err := Open(t.Context(), filepath.Join(directory, "missing")); file != nil || !errors.Is(err, os.ErrNotExist) {
		t.Fatal("missing file error changed", file, err)
	}
}

func TestCancelledFileInputDoesNotInspectPaths(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	path := filepath.Join(t.TempDir(), "missing")
	if file, err := Open(ctx, path); file != nil || !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled open inspected a path", file, err)
	}
	if data, err := Read(ctx, path, 1024); data != nil || !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled read inspected a path", data, err)
	}
}

func TestContextReaderStopsBeforeConsumingInput(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	input := bytes.NewBufferString("must remain unread")
	reader := contextReader{ctx, input}
	cancel()
	if n, err := reader.Read(make([]byte, 32)); n != 0 || !errors.Is(err, context.Canceled) || input.String() != "must remain unread" {
		t.Fatal("cancelled reader consumed bytes", n, err)
	}
}

func TestReadRequiresCompleteInputWithinLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "input")
	if err := os.WriteFile(path, []byte("12345"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, limit := range []int64{4, 5, 6} {
		data, err := Read(t.Context(), path, limit)
		streamed, streamErr := ReadAll(t.Context(), bytes.NewBufferString("12345"), limit)
		if limit < 5 {
			if data != nil || !errors.Is(err, ErrTooLarge) || streamed != nil || !errors.Is(streamErr, ErrTooLarge) {
				t.Fatal("oversized input was truncated or accepted", string(data), err, string(streamed), streamErr)
			}
		} else if err != nil || string(data) != "12345" || streamErr != nil || string(streamed) != "12345" {
			t.Fatal("complete input changed", string(data), err, string(streamed), streamErr)
		}
	}
	for _, limit := range []int64{-1, 0, math.MaxInt64} {
		if _, err := Read(t.Context(), path, limit); err == nil {
			t.Fatal("accepted invalid limit", limit)
		}
		if _, err := ReadAll(t.Context(), bytes.NewBufferString("12345"), limit); err == nil {
			t.Fatal("stream accepted invalid limit", limit)
		}
	}
}

func TestContextReaderStopsBetweenReads(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	input := &cancelAfterRead{cancel: cancel}
	data, err := io.ReadAll(ContextReader(ctx, input))
	if string(data) != "first chunk" || !errors.Is(err, context.Canceled) || input.reads != 1 {
		t.Fatal("reader consumed input after cancellation", string(data), err, input.reads)
	}
}

type cancelAfterRead struct {
	cancel context.CancelFunc
	reads  int
}

func (r *cancelAfterRead) Read(p []byte) (int, error) {
	r.reads++
	r.cancel()
	return copy(p, "first chunk"), nil
}
