// Package readers provides the built-in collection adapters. RootsMagic, Gramps
// XML and GEDCOM share read options, finishing, selection and planning; no
// dynamic plugin loader is needed.
package readers

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/collection/gedcom"
	"github.com/Loufe/grmps/internal/collection/grampsxml"
	"github.com/Loufe/grmps/internal/collection/rootsmagic"
	"github.com/Loufe/grmps/internal/fileinput"
)

func Read(ctx context.Context, path string, o collection.ReadOptions) (*collection.Snapshot, error) {
	file, err := fileinput.Open(ctx, path)
	if err != nil {
		return nil, err
	}
	header := make([]byte, 16)
	n, err := io.ReadFull(file, header)
	// Each adapter reopens the path, so the sniffed file need not stay open
	// for the whole read.
	_ = file.Close()
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, fmt.Errorf("read collection header: %w", err)
	}
	if strings.HasPrefix(string(header[:n]), "SQLite format 3\x00") {
		return rootsmagic.Read(ctx, path, o)
	}
	if n == 0 {
		return nil, fmt.Errorf("empty collection")
	}
	if text := bytes.TrimLeft(bytes.TrimPrefix(header[:n], []byte{0xef, 0xbb, 0xbf}), " \t\r\n"); bytes.HasPrefix(header[:n], []byte{0x1f, 0x8b}) || bytes.HasPrefix(text, []byte("<")) {
		return grampsxml.Read(ctx, path, o)
	}
	return gedcom.Read(ctx, path, o)
}
