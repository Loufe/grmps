package importplan

import (
	"context"
	"maps"
	"net/url"
	"path"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
)

type LiveEvidenceReport struct {
	CaptureReport
	Live EvidenceComparison `json:"live"`
}

type EvidenceComparison struct {
	Images []EvidenceImageComparison `json:"images"`
	Review string                    `json:"review"`
}

type EvidenceImageComparison struct {
	Ref        string              `json:"ref"`
	Status     string              `json:"status"`
	Candidates []EvidenceCandidate `json:"candidates"`
}

type EvidenceCandidate struct {
	EvidenceRecord
	MatchedBy        []string              `json:"matched_by"`
	Bytes            string                `json:"bytes"`
	ServerDigest     *fileinput.FileDigest `json:"server_digest,omitempty"`
	ReadError        string                `json:"read_error,omitempty"`
	ImageIDs         []string              `json:"image_ids,omitempty"`
	IdentityConflict bool                  `json:"identity_conflict,omitempty"`
	Path             string                `json:"path,omitempty"`
	Date             resource.Object       `json:"date,omitempty"`
	Provenance       string                `json:"provenance,omitempty"`
	OriginalURLs     []string              `json:"original_urls,omitempty"`
	OriginalFile     string                `json:"original_filename,omitempty"`
	Transcripts      []resource.RecordRef  `json:"transcripts,omitempty"`
	Citations        []EvidenceCitation    `json:"citations,omitempty"`
	Owners           []EvidenceOwner       `json:"owners,omitempty"`
	MediaChoice      *MatchChoice          `json:"media_choice,omitempty"`
}

type EvidenceRecord struct {
	resource.RecordRef
	Title string `json:"title,omitempty"`
}

type EvidenceCitation struct {
	EvidenceRecord
	Page         string               `json:"page,omitempty"`
	OriginalURLs []string             `json:"original_urls,omitempty"`
	Source       *EvidenceRecord      `json:"source,omitempty"`
	Transcripts  []resource.RecordRef `json:"transcripts,omitempty"`
}

type EvidenceOwner struct {
	EvidenceRecord
	Locations []string `json:"locations,omitempty"`
	Via       []string `json:"via,omitempty"`
}

func (r LiveEvidenceReport) RenderText(p *output.Layout) { output.WriteData(p, r) }

const evidenceImageID = "RootsMagic TreeShare anID"

// CompareLiveEvidence compares original bytes only for candidates selected by
// native metadata. Citations and transcripts remain evidence for review.
func CompareLiveEvidence(ctx context.Context, client *gramps.Client, bundle collection.Bundle, report CaptureReport) (LiveEvidenceReport, error) {
	result := LiveEvidenceReport{CaptureReport: report, Live: EvidenceComparison{
		Images: []EvidenceImageComparison{},
		Review: "Review media_choice under the bundle media ref in --choices. Byte equality identifies a file. Review the source, locator, owner and transcript for each act or entry separately.",
	}}
	if len(report.Images) == 0 {
		return result, nil
	}
	index, err := readEvidenceIndex(ctx, client)
	if err != nil {
		return result, err
	}
	manifests := make(map[string]collection.MediaFile, len(bundle.Media))
	for _, file := range bundle.Media {
		manifests[file.Ref] = file
	}
	checksums := map[string]string{}
	for _, record := range bundle.Records {
		if record.Media != nil {
			checksums[record.Ref] = record.Media.Checksum
		}
	}
	targets := []resource.Reference{}
	seen := map[string]bool{}
	for _, image := range report.Images {
		comparison := EvidenceImageComparison{Ref: image.Ref, Status: "no_candidates", Candidates: []EvidenceCandidate{}}
		hits := index.hints(image, checksums[image.Ref], manifests[image.Ref].NativeChecksum)
		for _, handle := range slices.Sorted(maps.Keys(hits)) {
			comparison.Candidates = append(comparison.Candidates, EvidenceCandidate{
				EvidenceRecord: EvidenceRecord{RecordRef: resource.RecordRef{Type: resource.Media.Singular, Handle: handle}},
				MatchedBy:      hits[handle],
			})
			if !seen[handle] {
				targets = append(targets, resource.Reference{Type: resource.Media, Handle: handle})
				seen[handle] = true
			}
		}
		result.Live.Images = append(result.Live.Images, comparison)
	}
	evidence, err := loadLiveEvidence(ctx, client, targets)
	if err != nil {
		return result, err
	}
	for i := range result.Live.Images {
		comparison := &result.Live.Images[i]
		for j, hit := range comparison.Candidates {
			candidate, err := evidence.candidate(ctx, hit, report.Images[i], manifests[comparison.Ref])
			if err != nil {
				return result, err
			}
			comparison.Candidates[j] = candidate
		}
		comparison.updateStatus()
	}
	return result, nil
}

type evidenceIndex map[[2]string][]string

func readEvidenceIndex(ctx context.Context, client *gramps.Client) (evidenceIndex, error) {
	live, err := resource.ReadCollection(ctx, client, "media/", url.Values{"keys": {"handle,path,checksum,attribute_list"}}, 500)
	if err != nil {
		return nil, err
	}
	index := evidenceIndex{}
	for _, record := range live.Records {
		for _, id := range nativeEvidenceImageIDs(record) {
			index.add("image_id", id, record)
		}
		for _, attr := range resource.List(record["attribute_list"]) {
			if resource.AttributeType(attr) == resource.OriginalFilenameAttribute {
				index.add("filename", evidenceBasename(attr.Str("value")), record)
			}
		}
		index.add("filename", evidenceBasename(record.Str("path")), record)
		index.add("stored_checksum", record.Str("checksum"), record)
	}
	return index, nil
}

func nativeEvidenceImageIDs(record resource.Object) []string {
	var ids []string
	for _, attr := range resource.List(record["attribute_list"]) {
		id := strings.TrimSpace(attr.Str("value"))
		if resource.AttributeType(attr) == evidenceImageID && id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

func evidenceBasename(value string) string {
	if value == "" {
		return ""
	}
	return path.Base(strings.ReplaceAll(value, "\\", "/"))
}

func (index evidenceIndex) add(field, value string, record resource.Object) {
	if value = evidenceHint(value); value != "" {
		key := [2]string{field, value}
		index[key] = append(index[key], record.Str("handle"))
	}
}

func evidenceHint(value string) string { return strings.ToLower(strings.TrimSpace(value)) }

func (index evidenceIndex) hints(image CaptureImage, checksum, native string) map[string][]string {
	hits := map[string][]string{}
	for _, hint := range [][2]string{
		{"image_id", image.ImageID}, {"stored_checksum", checksum}, {"stored_checksum", native},
		{"filename", evidenceBasename(image.File)}, {"filename", evidenceBasename(image.Path)},
	} {
		hint[1] = evidenceHint(hint[1])
		for _, handle := range index[hint] {
			if !slices.Contains(hits[handle], hint[0]) {
				hits[handle] = append(hits[handle], hint[0])
			}
		}
	}
	return hits
}

func (c *EvidenceImageComparison) updateStatus() {
	switch len(c.Candidates) {
	case 0:
	case 1:
		c.Status = c.Candidates[0].Bytes
		if c.Candidates[0].IdentityConflict {
			c.Status = "identity_conflict"
		}
	default:
		c.Status = "multiple_candidates"
	}
}
