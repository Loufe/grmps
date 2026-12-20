package collection

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/observe"
)

// StoredPath joins the media's folder and file with forward slashes.
func (m *Media) StoredPath() string {
	folder := strings.ReplaceAll(m.Folder, `\`, "/")
	file := strings.ReplaceAll(m.File, `\`, "/")
	if folder == "" {
		return file
	}
	return strings.TrimSuffix(folder, "/") + "/" + file
}

func ResolveMedia(ctx context.Context, s *Snapshot, root string) error {
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	info, err := os.Stat(root)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("--media-root must be a directory")
	}
	s.MediaRoot = root
	byPath, byName := map[string][]string{}, map[string][]string{}
	err = filepath.WalkDir(root, func(file string, entry fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(root, file)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		byPath[strings.ToLower(rel)] = append(byPath[strings.ToLower(rel)], rel)
		name := strings.ToLower(path.Base(rel))
		byName[name] = append(byName[name], rel)
		return nil
	})
	if err != nil {
		return fmt.Errorf("scan media root: %w", err)
	}
	verified := map[string]MediaFile{}
	for _, r := range s.Records {
		if r.Kind != "media" {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		file := strings.ReplaceAll(r.Media.File, `\`, "/")
		stored := r.Media.StoredPath()
		m := MediaFile{Ref: r.Ref, StoredPath: stored, Status: "missing", Candidates: []string{}}
		// Try the explicit stored relative path, then a filename containing a
		// relative path; absolute foreign paths fall back to a unique basename.
		for _, candidate := range []string{stored, file} {
			candidate = path.Clean(candidate)
			if candidate == "." || path.IsAbs(candidate) || candidate == ".." || strings.HasPrefix(candidate, "../") || strings.Contains(candidate, ":") {
				continue
			}
			if matches := byPath[strings.ToLower(candidate)]; len(matches) > 0 {
				m.Candidates = append(m.Candidates, matches...)
				m.Status = "matched_by_path"
				break
			}
		}
		if len(m.Candidates) == 0 && file != "" {
			m.Candidates = append(m.Candidates, byName[strings.ToLower(path.Base(file))]...)
			if len(m.Candidates) > 0 {
				m.Status = "matched_by_filename"
			}
		}
		slices.Sort(m.Candidates)
		if len(m.Candidates) > 1 {
			m.Status = "ambiguous"
		}
		if len(m.Candidates) == 1 {
			m.Path = m.Candidates[0]
			cached, exists := verified[m.Path]
			if !exists {
				observe.Emit(ctx, observe.Event{Kind: "progress", Message: "Hash original media " + m.Path})
				cached, err = inspectMediaFile(ctx, filepath.Join(root, filepath.FromSlash(m.Path)))
				if err != nil {
					return err
				}
				verified[m.Path] = cached
			}
			m.SHA256, m.Bytes, m.MIME = cached.SHA256, cached.Bytes, cached.MIME
			m.NativeChecksum = cached.NativeChecksum
		} else {
			s.report(Diagnostic{Severity: "warning", Code: "media_" + m.Status, Ref: r.Ref, Message: "original file " + m.Status + " under the supplied media root"})
		}
		s.Media = append(s.Media, m)
	}
	return nil
}

// inspectMediaFile hashes a media file and sniffs its MIME type from the
// leading bytes in one read.
func inspectMediaFile(ctx context.Context, file string) (MediaFile, error) {
	f, err := fileinput.Open(ctx, file)
	if err != nil {
		return MediaFile{}, err
	}
	defer func() { _ = f.Close() }()
	reader, digest := fileinput.ContextReader(ctx, f), fileinput.NewDigestWriter()
	// Gramps stores MD5 as its media lookup key. Only the SHA-256 and
	// length comparison against a server original establishes byte equality.
	native := md5.New()
	both := io.MultiWriter(native, digest)
	var head [512]byte
	n, err := io.ReadFull(io.TeeReader(reader, both), head[:])
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return MediaFile{}, err
	}
	if _, err := io.Copy(both, reader); err != nil {
		return MediaFile{}, err
	}
	if err := ctx.Err(); err != nil {
		return MediaFile{}, err
	}
	sum := digest.Digest()
	return MediaFile{NativeChecksum: hex.EncodeToString(native.Sum(nil)), SHA256: sum.SHA256, Bytes: sum.Bytes, MIME: http.DetectContentType(head[:n])}, nil
}
