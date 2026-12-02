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
		hash, err := fingerprintHash(r.Ref, content)
		if err != nil {
			return "", err
		}
		return hash, f.ctx.Err()
	}
	result, err := f.dependency(r.Ref, 0)
	if err != nil {
		return "", err
	}
	return result.hash, f.ctx.Err()
}

func (f *contentFingerprinter) dependency(ref string, depth int) (dependencyFingerprint, error) {
	if f.ctx.Err() != nil || depth > fingerprintDepthLimit || f.active[ref] {
		return dependencyFingerprint{}, nil
	}
	// A successful hash is reusable wherever its full dependency height fits.
	// An ancestor intersection implies a reachable cycle from ref, which
	// yields an empty hash on every path to ref.
	if cached, ok := f.memo[ref]; ok {
		if cached.hash != "" {
			if depth+cached.height > fingerprintDepthLimit {
				return dependencyFingerprint{}, nil
			}
			return cached, nil
		}
		if depth >= cached.failedAt {
			return cached, nil
		}
	}
	f.active[ref] = true
	result, err := f.hashDependency(ref, depth)
	delete(f.active, ref)
	if err == nil && f.ctx.Err() == nil {
		result.failedAt = depth
		f.memo[ref] = result
	}
	return result, err
}

func (f *contentFingerprinter) hashDependency(ref string, depth int) (dependencyFingerprint, error) {
	record, err := f.snapshot.Get(ref)
	if err != nil {
		return dependencyFingerprint{}, nil
	}
	if record.Kind == "person" {
		ids := identityKeys(*record)
		if len(ids) == 0 {
			return dependencyFingerprint{}, nil
		}
		slices.Sort(ids)
		hash, err := fingerprintHash(ref, ids)
		return dependencyFingerprint{hash: hash}, err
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
		owner, err := f.dependency(link.From, depth+1)
		if err != nil || owner.hash == "" {
			return dependencyFingerprint{}, err
		}
		height = max(height, owner.height+1)
		parts = append(parts, "owner/"+link.Kind+"/"+owner.hash)
	}
	for _, link := range f.snapshot.Outgoing(ref) {
		if !slices.Contains([]string{"source", "place", "site", "parent_place", "repository", "template", "father", "mother", "child"}, link.Kind) {
			continue
		}
		target, err := f.dependency(link.To, depth+1)
		if err != nil || target.hash == "" {
			return dependencyFingerprint{}, err
		}
		height = max(height, target.height+1)
		parts = append(parts, "target/"+link.Kind+"/"+target.hash)
	}
	if file, ok := f.snapshot.MediaFile(ref); ok && record.Kind == "media" {
		if file.SHA256 == "" {
			return dependencyFingerprint{}, nil
		}
		parts = append(parts, "bytes/"+file.SHA256)
	}
	slices.Sort(parts)
	hash, err := fingerprintHash(ref, []any{record.Kind, record.Label, raw, record.Fields, record.Date, typedContent(*record), parts})
	return dependencyFingerprint{hash: hash, height: height}, err
}

func fingerprintHash(ref string, value any) (string, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return "", fmt.Errorf("encode fingerprint for %s: %w", ref, err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(data)), nil
}
