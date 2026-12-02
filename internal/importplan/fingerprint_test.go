package importplan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
)

func TestContentFingerprintSharedPlaces(t *testing.T) {
	const layers = 16
	s := &collection.Snapshot{}
	for layer := 0; layer <= layers; layer++ {
		width := 2
		if layer == 0 {
			width = 1
		}
		for node := range width {
			ref := fmt.Sprintf("place:%d-%d", layer, node)
			s.Records = append(s.Records, fingerprintPlace(ref))
			if layer < layers {
				for parent := range 2 {
					to := fmt.Sprintf("place:%d-%d", layer+1, parent)
					s.Links = append(s.Links, fingerprintParent(ref, to))
				}
			}
		}
	}
	if err := s.Index(); err != nil {
		t.Fatal(err)
	}
	fingerprints := newContentFingerprinter(t.Context(), s)
	got, err := fingerprints.content(s.Records[0])
	const want = "35067966f401f716ad74821b30442bb2e26a1d7722564acd7452374b535ef740"
	if err != nil || got != want {
		t.Fatalf("fingerprint = %q, %v; want %s", got, err, want)
	}
	if len(fingerprints.memo) != len(s.Records) {
		t.Fatalf("memoized %d fingerprints for %d records", len(fingerprints.memo), len(s.Records))
	}
}

func TestContentFingerprintDepthLimit(t *testing.T) {
	s := &collection.Snapshot{}
	for i := range 67 {
		ref := fmt.Sprintf("place:%d", i)
		s.Records = append(s.Records, fingerprintPlace(ref))
		if i > 0 {
			s.Links = append(s.Links, fingerprintParent(s.Records[i-1].Ref, ref))
		}
	}
	if err := s.Index(); err != nil {
		t.Fatal(err)
	}
	for _, order := range [][]int{{0, 2, 1, 2}, {2, 1, 0, 2}} {
		fingerprints := newContentFingerprinter(t.Context(), s)
		for _, i := range order {
			got, err := fingerprints.content(s.Records[i])
			if err != nil || (got != "") != (i == 2) {
				t.Fatalf("order %v, root %d: fingerprint = %q, %v", order, i, got, err)
			}
		}
	}
}

func TestContentFingerprintCycleAndCancellation(t *testing.T) {
	a, b, c := fingerprintPlace("place:a"), fingerprintPlace("place:b"), fingerprintPlace("place:c")
	s := &collection.Snapshot{
		Records: []collection.Record{a, b, c},
		Links:   []collection.Link{fingerprintParent(a.Ref, b.Ref), fingerprintParent(b.Ref, a.Ref)},
	}
	if err := s.Index(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	fingerprints := newContentFingerprinter(ctx, s)
	for _, record := range []collection.Record{a, b} {
		if got, err := fingerprints.content(record); err != nil || got != "" {
			t.Fatalf("cycle %s: fingerprint = %q, %v", record.Ref, got, err)
		}
	}
	if got, err := fingerprints.content(c); err != nil || got == "" {
		t.Fatalf("unrelated place: fingerprint = %q, %v", got, err)
	}
	cancel()
	if got, err := fingerprints.content(c); !errors.Is(err, context.Canceled) || got != "" {
		t.Fatalf("canceled lookup of memoized fingerprint = %q, %v", got, err)
	}
}

func TestContentFingerprintReportsInvalidDependency(t *testing.T) {
	child, parent := fingerprintPlace("place:child"), fingerprintPlace("place:parent")
	parent.Raw = collection.Row{"Latitude": math.Inf(1)}
	s := &collection.Snapshot{
		Records: []collection.Record{child, parent},
		Links:   []collection.Link{fingerprintParent(child.Ref, parent.Ref)},
	}
	if err := s.Index(); err != nil {
		t.Fatal(err)
	}
	got, err := newContentFingerprinter(t.Context(), s).content(child)
	var invalid *json.UnsupportedValueError
	if got != "" || !errors.As(err, &invalid) || !strings.Contains(err.Error(), parent.Ref) {
		t.Fatalf("fingerprint = %q, %v; want encoding error for %s", got, err, parent.Ref)
	}
}

// A source comparison reports a record or link value JSON cannot encode
// instead of comparing a hash of empty input.
func TestSourceComparisonReportsUnencodableValues(t *testing.T) {
	snapshot := func(recordRaw, linkRaw collection.Row) *collection.Snapshot {
		child, parent := fingerprintPlace("place:child"), fingerprintPlace("place:parent")
		parent.Raw = recordRaw
		link := fingerprintParent(child.Ref, parent.Ref)
		link.Raw = linkRaw
		s := &collection.Snapshot{Records: []collection.Record{child, parent}, Links: []collection.Link{link}}
		if err := s.Index(); err != nil {
			t.Fatal(err)
		}
		return s
	}
	invalid := collection.Row{"Latitude": math.Inf(1)}
	var unsupported *json.UnsupportedValueError
	s := snapshot(invalid, nil)
	if _, err := comparisonOf(s, s); !errors.As(err, &unsupported) || !strings.Contains(err.Error(), "place:parent") {
		t.Fatalf("record token error = %v", err)
	}
	s = snapshot(nil, invalid)
	p, err := comparisonOf(s, s)
	if err != nil {
		t.Fatal(err)
	}
	child, _ := s.Get("place:child")
	if content, err := p.content(s, *child); content != nil || !errors.As(err, &unsupported) || !strings.Contains(err.Error(), "place:parent") {
		t.Fatalf("link content = %v, %v", content, err)
	}
}

func fingerprintPlace(ref string) collection.Record {
	return collection.Record{Ref: ref, Kind: "place", Label: ref, Place: &collection.Place{}}
}

func fingerprintParent(from, to string) collection.Link {
	return collection.Link{Kind: "parent_place", From: from, To: to}
}
