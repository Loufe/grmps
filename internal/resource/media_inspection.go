package resource

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path/filepath"

	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/gramps"
)

// MediaOriginal describes bytes read from a local original. MIME is a hint;
// callers may supply an explicit media type. Verification requires a readback.
type MediaOriginal struct {
	fileinput.FileDigest
	MIME string
}

// FileVerification is a server original's digest and whether it matched the
// expected local digest.
type FileVerification struct {
	fileinput.FileDigest
	Verified bool `json:"verified"`
}

// InspectMedia hashes a local original with bounded memory. A nonnil destination receives the checked bytes during the same pass.
func InspectMedia(ctx context.Context, path string, into io.Writer) (MediaOriginal, error) {
	file, err := fileinput.Open(ctx, path)
	if err != nil {
		return MediaOriginal{}, err
	}
	defer func() { _ = file.Close() }()
	reader := fileinput.ContextReader(ctx, file)
	var sample [512]byte
	n, err := io.ReadFull(reader, sample[:])
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return MediaOriginal{}, err
	}
	if n == 0 {
		return MediaOriginal{}, fmt.Errorf("upload file is empty")
	}
	writer := fileinput.NewDigestWriter()
	dest := io.Writer(writer)
	if into != nil {
		dest = io.MultiWriter(into, writer)
	}
	if _, err := dest.Write(sample[:n]); err != nil {
		return MediaOriginal{}, err
	}
	if _, err := io.Copy(dest, reader); err != nil {
		return MediaOriginal{}, err
	}
	if err := ctx.Err(); err != nil {
		return MediaOriginal{}, err
	}
	contentType := mime.TypeByExtension(filepath.Ext(path))
	if contentType == "" {
		contentType = http.DetectContentType(sample[:n])
	}
	return MediaOriginal{FileDigest: writer.Digest(), MIME: contentType}, nil
}

// VerifyMedia resolves a media ID or handle and compares the local file with its streamed server original.
func VerifyMedia(ctx context.Context, client *gramps.Client, ref string, original io.Reader) (FileVerification, error) {
	record, err := NewLookup(client).Find(ctx, Media, ref)
	if err != nil {
		return FileVerification{}, err
	}
	local := fileinput.NewDigestWriter()
	if _, err := io.Copy(local, fileinput.ContextReader(ctx, original)); err != nil {
		return FileVerification{}, err
	}
	return VerifyMediaDigest(ctx, client, record.Str("handle"), local.Digest())
}

// VerifyMediaDigest streams the server original and compares an already checked
// digest. Snapshot uploads need no second local hashing pass.
func VerifyMediaDigest(ctx context.Context, client *gramps.Client, handle string, local fileinput.FileDigest) (FileVerification, error) {
	remote, err := MediaOriginalDigest(ctx, client, handle)
	if err != nil {
		return FileVerification{}, err
	}
	result := FileVerification{FileDigest: remote, Verified: remote == local}
	if !result.Verified {
		return result, fmt.Errorf("media %s original file differs: local %d bytes SHA256 %s, server %d bytes SHA256 %s", handle, local.Bytes, local.SHA256, result.Bytes, result.SHA256)
	}
	return result, nil
}
