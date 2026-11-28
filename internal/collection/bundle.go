package collection

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"

	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/jsoninput"
)

// ValidateVersion refuses interpreted exports with older ownership semantics.
// Snapshot envelopes keep their separate raw-source format version.
func (b Bundle) ValidateVersion() error {
	if b.Version != BundleVersion {
		return fmt.Errorf("unsupported collection bundle version %d (expected %d); re-extract the retained original before matching or importing", b.Version, BundleVersion)
	}
	return nil
}

func LoadBundle(ctx context.Context, path string) (Bundle, error) {
	data, err := fileinput.Read(ctx, path, fileinput.MaxBufferedInputBytes)
	if err != nil {
		return Bundle{}, err
	}
	var b Bundle
	if err := jsoninput.DecodeStrict(data, &b); err != nil {
		return b, err
	}
	if err := b.ValidateVersion(); err != nil {
		return b, err
	}
	hash, hashErr := hex.DecodeString(b.Origin.SHA256)
	if hashErr != nil || len(hash) != 32 || len(b.Selected) == 0 {
		return b, fmt.Errorf("unsupported or invalid collection bundle; re-extract the original with current collection extract before matching or importing")
	}
	if err := b.Selection.Validate(); err != nil {
		return b, err
	}
	s, err := b.Snapshot()
	if err != nil {
		return b, err
	}
	selected := map[string]bool{}
	members := map[string]bool{}
	for _, record := range b.Records {
		members[record.Ref] = true
	}
	for _, boundary := range b.Boundaries {
		if boundary.Ref != boundary.Person.Ref || boundary.Person.Kind != "person" {
			return b, fmt.Errorf("invalid boundary %s", boundary.Ref)
		}
	}
	for _, ref := range b.Selected {
		if selected[ref] || !members[ref] {
			return b, fmt.Errorf("duplicate or boundary-selected person %s", ref)
		}
		selected[ref] = true
		r, err := s.Get(ref)
		if err != nil || r.Kind != "person" {
			return b, fmt.Errorf("invalid selected person %s", ref)
		}
	}
	return b, nil
}
func (b Bundle) Snapshot() (*Snapshot, error) {
	s := &Snapshot{Version: SnapshotVersion, Origin: b.Origin, Tables: b.Tables, Records: append([]Record{}, b.Records...), Links: b.Links, MediaRoot: b.MediaRoot, Media: b.Media, Diagnostics: append([]Diagnostic{}, b.Diagnostics...), Complete: b.Complete}
	for _, boundary := range b.Boundaries {
		s.Records = append(s.Records, boundary.Person)
	}
	if err := s.Index(); err != nil {
		return nil, err
	}
	if len(s.Diagnostics) > len(b.Diagnostics) {
		return nil, fmt.Errorf("bundle has dangling references")
	}
	return s, nil
}

// BundleSummary is a bundle's source file, its selected people, how many records of each kind it holds, the people kept as boundaries, and its diagnostics and completeness.
type BundleSummary struct {
	Origin      Origin         `json:"origin"`
	Selected    []string       `json:"selected"`
	Counts      map[string]int `json:"counts"`
	Boundary    []Boundary     `json:"boundary"`
	Diagnostics []Diagnostic   `json:"diagnostics"`
	Complete    bool           `json:"complete"`
}

func (b Bundle) Summary() BundleSummary {
	counts := map[string]int{}
	for _, r := range b.Records {
		counts[r.Kind]++
	}
	return BundleSummary{Origin: b.Origin, Selected: b.Selected, Counts: counts, Boundary: b.Boundaries, Diagnostics: b.Diagnostics, Complete: b.Complete}
}

// EncodeBundle has no file-writing policy; callers create private output files.
func EncodeBundle(ctx context.Context, w io.Writer, b Bundle) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return json.NewEncoder(w).Encode(b)
}
