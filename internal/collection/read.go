package collection

import (
	"context"
	"errors"

	"github.com/Loufe/grmps/internal/fileinput"
)

// ReadOptions are shared by every collection adapter. MediaRoot, when set, is
// searched for each media record's file; otherwise media stay unchecked.
type ReadOptions struct{ MediaRoot string }

// NewSnapshot starts a complete snapshot of origin with no content.
func NewSnapshot(origin Origin) *Snapshot {
	return &Snapshot{Version: SnapshotVersion, Origin: origin, Schema: []SchemaEntry{}, Tables: []Table{}, Records: []Record{}, Links: []Link{}, Media: []MediaFile{}, Diagnostics: []Diagnostic{}, Complete: true}
}

// Finish completes an indexed adapter read: it inspects media files and then
// confirms the source still has the hash and size it was read with,
// returning changed as the error otherwise.
func (s *Snapshot) Finish(ctx context.Context, options ReadOptions, changed string) error {
	if options.MediaRoot != "" {
		if err := ResolveMedia(ctx, s, options.MediaRoot); err != nil {
			return err
		}
	} else {
		for _, r := range s.Records {
			if r.Kind == "media" {
				s.Media = append(s.Media, MediaFile{Ref: r.Ref, StoredPath: r.Media.StoredPath(), Status: "not_checked", Candidates: []string{}})
			}
		}
	}
	after, err := fileinput.Digest(ctx, s.Origin.Path)
	if err != nil {
		return err
	}
	if after.SHA256 != s.Origin.SHA256 || after.Bytes != s.Origin.Bytes {
		return errors.New(changed)
	}
	return nil
}
