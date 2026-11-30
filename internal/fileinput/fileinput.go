// Package fileinput opens named input paths without accepting streams or devices.
package fileinput

import (
	"bufio"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
)

// ErrNotRegular reports a stream, device or directory used as a named input.
var ErrNotRegular = errors.New("input path must be a regular file")

// ErrTooLarge reports input that exceeds the caller's byte limit.
var ErrTooLarge = errors.New("input exceeds size limit")

// MaxBufferedInputBytes bounds input read completely into memory: JSON
// arguments, request bodies, saved plans, receipts and other state files.
const MaxBufferedInputBytes = 256 << 20

// Open validates the path and the opened descriptor. On Unix, nonblocking open
// also prevents a replacement FIFO from blocking between Stat and Open.
// Symlinks to regular files are allowed. The caller owns the returned file.
func Open(ctx context.Context, path string) (*os.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, &os.PathError{Op: "open", Path: path, Err: ErrNotRegular}
	}
	file, err := openFile(ctx, path)
	if err != nil {
		return nil, err
	}
	info, err = file.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = &os.PathError{Op: "open", Path: path, Err: ErrNotRegular}
	}
	if cause := ctx.Err(); cause != nil {
		err = cause
	}
	if err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return file, nil
}

// Read returns complete file bytes up to maxBytes, checking cancellation between
// reads. It rejects an oversized file rather than returning truncated input.
func Read(ctx context.Context, path string, maxBytes int64) ([]byte, error) {
	if err := checkLimit(maxBytes); err != nil {
		return nil, err
	}
	file, err := Open(ctx, path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	var data []byte
	if info.Size() > maxBytes {
		err = tooLarge(maxBytes)
	} else {
		data, err = ReadAll(ctx, file, maxBytes)
	}
	if errors.Is(err, ErrTooLarge) {
		return nil, &os.PathError{Op: "read", Path: path, Err: err}
	}
	return data, err
}

// ReadAll returns everything input holds up to maxBytes, checking cancellation
// between reads. It reads one extra byte to reject oversized input rather than
// return a truncated prefix.
func ReadAll(ctx context.Context, input io.Reader, maxBytes int64) ([]byte, error) {
	if err := checkLimit(maxBytes); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(ContextReader(ctx, input), maxBytes+1))
	if cause := ctx.Err(); cause != nil {
		return nil, cause
	}
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, tooLarge(maxBytes)
	}
	return data, nil
}

func checkLimit(maxBytes int64) error {
	if maxBytes <= 0 || maxBytes == math.MaxInt64 {
		return errors.New("input limit must be positive and leave room for an overflow byte")
	}
	return nil
}

func tooLarge(maxBytes int64) error { return fmt.Errorf("%w (%d bytes)", ErrTooLarge, maxBytes) }

// Decompress reads input through gzip when it begins with the gzip magic
// number, as a compressed Gramps XML file does, and unchanged otherwise.
func Decompress(input io.Reader) (io.Reader, error) {
	buffered := bufio.NewReader(input)
	if magic, _ := buffered.Peek(2); len(magic) < 2 || magic[0] != 0x1f || magic[1] != 0x8b {
		return buffered, nil
	}
	return gzip.NewReader(buffered)
}

// ContextReader stops reading once ctx ends, so long copies honor cancellation.
func ContextReader(ctx context.Context, reader io.Reader) io.Reader {
	return contextReader{ctx, reader}
}

type contextReader struct {
	ctx context.Context
	io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}
