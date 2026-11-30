package fileinput

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"hash"
	"io"
)

type FileDigest struct {
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

// DigestWriter hashes (SHA-256) and counts the bytes written through it.
type DigestWriter struct {
	hash  hash.Hash
	bytes int64
}

func NewDigestWriter() *DigestWriter { return &DigestWriter{hash: sha256.New()} }

func (w *DigestWriter) Write(p []byte) (int, error) {
	n, err := w.hash.Write(p)
	w.bytes += int64(n)
	return n, err
}

func (w *DigestWriter) Digest() FileDigest {
	return FileDigest{w.bytes, hex.EncodeToString(w.hash.Sum(nil))}
}

// Digest hashes and counts a regular file using bounded memory and cancellation.
func Digest(ctx context.Context, path string) (FileDigest, error) {
	file, err := Open(ctx, path)
	if err != nil {
		return FileDigest{}, err
	}
	defer func() { _ = file.Close() }()
	digest := NewDigestWriter()
	if _, err := io.Copy(digest, ContextReader(ctx, file)); err != nil {
		return FileDigest{}, err
	}
	if err := ctx.Err(); err != nil {
		return FileDigest{}, err
	}
	return digest.Digest(), nil
}
