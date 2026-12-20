package importplan

import (
	"context"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
)

type evidenceDigest struct {
	file fileinput.FileDigest
	err  error
}

type liveEvidence struct {
	client  *gramps.Client
	lookup  *resource.Lookup
	owners  map[string][]resource.Object
	digests map[string]evidenceDigest
}

// loadLiveEvidence reads provenance records, owner context, citations,
// sources and notes in batches. Server original files are streamed separately.
func loadLiveEvidence(ctx context.Context, client *gramps.Client, targets []resource.Reference) (liveEvidence, error) {
	lookup := resource.NewLookup(client)
	owners, err := lookup.RecordOwnersBatch(ctx, targets, 2)
	e := liveEvidence{client: client, lookup: lookup, owners: owners, digests: map[string]evidenceDigest{}}
	if err != nil {
		return e, err
	}
	citations, details := []resource.Reference{}, []resource.Reference{}
	for _, target := range targets {
		record, err := lookup.ByHandle(ctx, target.Type, target.Handle)
		if err != nil {
			return e, err
		}
		citations = appendEvidenceRefs(citations, record, "citation_list", resource.Citations)
		details = appendEvidenceRefs(details, record, "note_list", resource.Notes)
		for _, owner := range owners["media/"+target.Handle] {
			if owner.Str("type") == resource.Citations.Singular {
				citations = append(citations, resource.Reference{Type: resource.Citations, Handle: owner.Str("handle")})
			}
		}
	}
	if err := lookup.BatchReferences(ctx, citations); err != nil {
		return e, err
	}
	for _, ref := range citations {
		record, err := lookup.ByHandle(ctx, ref.Type, ref.Handle)
		if err != nil {
			return e, err
		}
		if handle := record.Str("source_handle"); handle != "" {
			details = append(details, resource.Reference{Type: resource.Sources, Handle: handle})
		}
		details = appendEvidenceRefs(details, record, "note_list", resource.Notes)
	}
	return e, lookup.BatchReferences(ctx, details)
}

func appendEvidenceRefs(refs []resource.Reference, record resource.Object, field string, kind resource.Type) []resource.Reference {
	handles, _, _ := record.HandlesField(field)
	for _, handle := range handles {
		refs = append(refs, resource.Reference{Type: kind, Handle: handle})
	}
	return refs
}

func evidenceRecord(kind resource.Type, record resource.Object) EvidenceRecord {
	return EvidenceRecord{RecordRef: resource.RefOf(kind, record), Title: kind.Title(record)}
}

func (e liveEvidence) candidate(ctx context.Context, hit EvidenceCandidate, image CaptureImage, file collection.MediaFile) (EvidenceCandidate, error) {
	record, err := e.lookup.ByHandle(ctx, resource.Media, hit.Handle)
	if err != nil {
		return hit, err
	}
	hit.EvidenceRecord = evidenceRecord(resource.Media, record)
	hit.ImageIDs = nativeEvidenceImageIDs(record)
	if id := evidenceHint(image.ImageID); id != "" {
		hit.IdentityConflict = slices.ContainsFunc(hit.ImageIDs, func(value string) bool {
			return evidenceHint(value) != id
		})
	}
	hit.Path, hit.Date = record.Str("path"), record.Obj("date")
	hit.Provenance = resource.AttributeValue(record, resource.ProvenanceAttribute)
	hit.OriginalFile = resource.AttributeValue(record, resource.OriginalFilenameAttribute)
	hit.OriginalURLs = resource.OriginalURLs(record)
	hit.Transcripts, err = e.transcripts(ctx, record)
	if err != nil {
		return hit, err
	}
	citations := appendEvidenceRefs(nil, record, "citation_list", resource.Citations)
	for _, item := range e.owners["media/"+hit.Handle] {
		kind, ok := resource.Find(item.Str("type"))
		if !ok {
			continue
		}
		locations, _ := item["locations"].([]string)
		via, _ := item["via"].([]string)
		hit.Owners = append(hit.Owners, EvidenceOwner{EvidenceRecord: evidenceRecord(kind, item.Obj("record")), Locations: locations, Via: via})
		if kind == resource.Citations {
			citations = append(citations, resource.Reference{Type: kind, Handle: item.Str("handle")})
		}
	}
	seen := map[string]bool{}
	for _, ref := range citations {
		if seen[ref.Handle] {
			continue
		}
		seen[ref.Handle] = true
		citation, err := e.citation(ctx, ref.Handle)
		if err != nil {
			return hit, err
		}
		hit.Citations = append(hit.Citations, citation)
	}
	e.compareBytes(ctx, &hit, file)
	return hit, ctx.Err()
}

func (e liveEvidence) compareBytes(ctx context.Context, hit *EvidenceCandidate, file collection.MediaFile) {
	hit.Bytes = "bundle_original_unverified"
	if file.SHA256 == "" {
		return
	}
	digest, found := e.digests[hit.Handle]
	if !found {
		digest.file, digest.err = resource.MediaOriginalDigest(ctx, e.client, hit.Handle)
		e.digests[hit.Handle] = digest
	}
	if digest.err != nil {
		hit.Bytes, hit.ReadError = "server_original_unverified", digest.err.Error()
		return
	}
	hit.ServerDigest = &digest.file
	if digest.file.Bytes != file.Bytes || !strings.EqualFold(digest.file.SHA256, file.SHA256) {
		hit.Bytes = "different_bytes"
		return
	}
	hit.Bytes = "exact_bytes"
	if !hit.IdentityConflict {
		hit.MediaChoice = &MatchChoice{Action: ActionExisting, Ref: hit.Handle}
	}
}

func (e liveEvidence) citation(ctx context.Context, handle string) (EvidenceCitation, error) {
	record, err := e.lookup.ByHandle(ctx, resource.Citations, handle)
	if err != nil {
		return EvidenceCitation{}, err
	}
	c := EvidenceCitation{EvidenceRecord: evidenceRecord(resource.Citations, record), Page: record.Str("page"), OriginalURLs: resource.OriginalURLs(record)}
	if ref := record.Str("source_handle"); ref != "" {
		source, err := e.lookup.ByHandle(ctx, resource.Sources, ref)
		if err != nil {
			return c, err
		}
		view := evidenceRecord(resource.Sources, source)
		c.Source = &view
	}
	c.Transcripts, err = e.transcripts(ctx, record)
	return c, err
}

func (e liveEvidence) transcripts(ctx context.Context, record resource.Object) ([]resource.RecordRef, error) {
	var notes []resource.RecordRef
	for _, ref := range appendEvidenceRefs(nil, record, "note_list", resource.Notes) {
		note, err := e.lookup.ByHandle(ctx, ref.Type, ref.Handle)
		if err != nil {
			return nil, err
		}
		if candidate, _ := resource.TranscriptionStatus(note); candidate {
			id := resource.RefOf(resource.Notes, note)
			if !slices.Contains(notes, id) {
				notes = append(notes, id)
			}
		}
	}
	return notes, nil
}
