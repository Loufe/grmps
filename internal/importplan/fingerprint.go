package importplan

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/collection"
)

const fingerprintDepthLimit = 64

type dependencyFingerprint struct {
	hash   string
	height int
	// An empty hash at this depth also fails with less depth remaining.
	failedAt int
}

// contentFingerprinter shares semantic hashes and owner identities across one
// snapshot. Only unique fingerprints in both collections can be reused.
type contentFingerprinter struct {
	ctx      context.Context
	snapshot *collection.Snapshot
	active   map[string]bool
	memo     map[string]dependencyFingerprint
}

func newContentFingerprinter(ctx context.Context, s *collection.Snapshot) *contentFingerprinter {
	return &contentFingerprinter{ctx: ctx, snapshot: s, active: map[string]bool{}, memo: map[string]dependencyFingerprint{}}
}

func (f *contentFingerprinter) content(r collection.Record) (string, error) {
	if err := f.ctx.Err(); err != nil {
		return "", err
	}
	if r.Kind == "person" {
		content := []any{r.Evidence, r.Private}
		for _, record := range f.snapshot.Names(r.Ref) {
			content = append(content, []any{record.Name, record.Private})
		}
		data, _ := json.Marshal(content)
		return fmt.Sprintf("%x", sha256.Sum256(data)), f.ctx.Err()
	}
	return f.dependency(r.Ref, 0).hash, f.ctx.Err()
}

func (f *contentFingerprinter) dependency(ref string, depth int) dependencyFingerprint {
	if f.ctx.Err() != nil || depth > fingerprintDepthLimit || f.active[ref] {
		return dependencyFingerprint{}
	}
	// A successful hash is reusable wherever its full dependency height fits.
	// An ancestor intersection implies a reachable cycle from ref, which
	// yields an empty hash on every path to ref.
	if cached, ok := f.memo[ref]; ok {
		if cached.hash != "" {
			if depth+cached.height > fingerprintDepthLimit {
				return dependencyFingerprint{}
			}
			return cached
		}
		if depth >= cached.failedAt {
			return cached
		}
	}
	f.active[ref] = true
	result := f.hashDependency(ref, depth)
	delete(f.active, ref)
	if f.ctx.Err() == nil {
		result.failedAt = depth
		f.memo[ref] = result
	}
	return result
}

func (f *contentFingerprinter) hashDependency(ref string, depth int) dependencyFingerprint {
	record, err := f.snapshot.Get(ref)
	if err != nil {
		return dependencyFingerprint{}
	}
	if record.Kind == "person" {
		ids := identityKeys(*record)
		if len(ids) == 0 {
			return dependencyFingerprint{}
		}
		slices.Sort(ids)
		data, _ := json.Marshal(ids)
		return dependencyFingerprint{hash: fmt.Sprintf("%x", sha256.Sum256(data))}
	}
	raw := comparisonRow(record.Raw)
	for key := range raw {
		// Ordering is a property of the owner, not of this record's content.
		if lower := strings.ToLower(key); lower == "childorder" || lower == "sortorder" {
			delete(raw, key)
		}
	}
	parts := []string{}
	height := 0
	for _, link := range f.snapshot.Incoming(ref) {
		if !slices.Contains([]string{"name", "attribute", "address", "association", "citation", "event", "media", "note", "url"}, link.Kind) {
			continue
		}
		owner := f.dependency(link.From, depth+1)
		if owner.hash == "" {
			return dependencyFingerprint{}
		}
		height = max(height, owner.height+1)
		parts = append(parts, "owner/"+link.Kind+"/"+owner.hash)
	}
	for _, link := range f.snapshot.Outgoing(ref) {
		if !slices.Contains([]string{"source", "place", "site", "parent_place", "repository", "template", "father", "mother", "child"}, link.Kind) {
			continue
		}
		target := f.dependency(link.To, depth+1)
		if target.hash == "" {
			return dependencyFingerprint{}
		}
		height = max(height, target.height+1)
		parts = append(parts, "target/"+link.Kind+"/"+target.hash)
	}
	if file, ok := f.snapshot.MediaFile(ref); ok && record.Kind == "media" {
		if file.SHA256 == "" {
			return dependencyFingerprint{}
		}
		parts = append(parts, "bytes/"+file.SHA256)
	}
	slices.Sort(parts)
	data, _ := json.Marshal([]any{record.Kind, record.Label, raw, record.Fields, record.Date, typedContent(*record), parts})
	return dependencyFingerprint{hash: fmt.Sprintf("%x", sha256.Sum256(data)), height: height}
}
