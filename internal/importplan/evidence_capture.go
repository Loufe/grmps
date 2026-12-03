package importplan

import (
	"encoding/hex"
	"fmt"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
)

// CapturedImage carries evidence read before a RootsMagic bundle exists.
// ImageID is the original TreeShare image key, independent of row numbers.
type CapturedImage struct {
	ImageID string `json:"image_id,omitempty"`
	SHA256  string `json:"sha256,omitempty"`
	Locator string `json:"locator,omitempty"`
	ReviewedMedia
}

func (c CapturedImage) RenderText(p *output.Layout) { output.WriteData(p, c) }

// Validate checks the file's structure before capture, when the original
// cannot yet be matched to an extracted bundle.
func (c CapturedImage) Validate() error {
	if err := c.validateIdentity(); err != nil {
		return err
	}
	if strings.TrimSpace(c.Date) != "" {
		if _, err := dates.ParseDate(c.Date); err != nil {
			return err
		}
	}
	return resource.ValidateOriginalURL(c.OriginalURL)
}

type CaptureReport struct {
	Images    []CaptureImage  `json:"images"`
	Unmatched []CapturedImage `json:"unmatched,omitempty"`
	Draft     EvidenceReview  `json:"draft"`
}

type CaptureImage struct {
	Ref       string            `json:"ref"`
	ImageID   string            `json:"image_id,omitempty"`
	File      string            `json:"file"`
	Path      string            `json:"path,omitempty"`
	Status    string            `json:"status"`
	SHA256    string            `json:"sha256,omitempty"`
	Captured  bool              `json:"captured"`
	Locator   string            `json:"locator,omitempty"`
	Citations []CaptureCitation `json:"citations,omitempty"`
	Owners    []CaptureOwner    `json:"owners,omitempty"`
}

type CaptureCitation struct {
	Ref    string         `json:"ref"`
	Key    string         `json:"tree_share_id,omitempty"`
	Owners []CaptureOwner `json:"owners,omitempty"`
}

type CaptureOwner struct {
	Ref   string `json:"ref"`
	Label string `json:"label,omitempty"`
	Date  string `json:"source_date,omitempty"`
}

func (r CaptureReport) RenderText(p *output.Layout) { output.WriteData(p, r) }

// BindEvidenceCapture joins original scan identities to the bundle. It
// preserves readings verbatim and leaves their accuracy to the reviewer.
func BindEvidenceCapture(b collection.Bundle, capture []CapturedImage) (CaptureReport, error) {
	hash, err := BundleHash(b)
	if err != nil {
		return CaptureReport{}, err
	}
	snapshot, err := b.Snapshot()
	if err != nil {
		return CaptureReport{}, err
	}
	result := CaptureReport{
		Images: listCaptureImages(b, snapshot),
		Draft: EvidenceReview{
			BundleSHA256: hash,
			Citations:    map[string]ReviewedCitation{},
			Media:        map[string]ReviewedMedia{},
		},
	}
	for _, entry := range capture {
		image, err := findCapturedImage(result.Images, entry)
		if err != nil {
			return CaptureReport{}, err
		}
		if image == nil {
			result.Unmatched = append(result.Unmatched, entry)
			continue
		}
		if image.Captured {
			return CaptureReport{}, fmt.Errorf("multiple captures for %s (%s); combine their entries in one transcript", image.Ref, image.File)
		}
		image.Captured, image.Locator = true, entry.Locator
		result.Draft.Media[image.Ref] = entry.ReviewedMedia
	}
	result.draftLocators()
	return result, nil
}

func (r *CaptureReport) draftLocators() {
	// One scan can span distinct acts, and two scans can cite the same act.
	// Suggest a group only when its candidate associations are unambiguous.
	uses := map[string]int{}
	candidates := map[string][]string{}
	for _, image := range r.Images {
		if image.Locator == "" {
			continue
		}
		refs := exactCaptureCitations(image.Citations)
		candidates[image.Ref] = refs
		for _, ref := range refs {
			uses[ref]++
		}
	}
	for _, image := range r.Images {
		refs := candidates[image.Ref]
		if len(refs) == 0 || slices.ContainsFunc(refs, func(ref string) bool { return uses[ref] > 1 }) {
			continue
		}
		r.Draft.Citations[refs[0]] = ReviewedCitation{
			Page: image.Locator, OriginalURL: r.Draft.Media[image.Ref].OriginalURL, SameDocument: refs[1:],
		}
	}
}

func listCaptureImages(b collection.Bundle, s *collection.Snapshot) []CaptureImage {
	images := []CaptureImage{}
	for _, record := range b.Records {
		if record.Kind != "media" || record.Media == nil {
			continue
		}
		file, _ := s.MediaFile(record.Ref)
		image := CaptureImage{
			Ref: record.Ref, ImageID: treeShareKey(&record), Status: file.Status,
			File: record.Media.File, Path: file.Path, SHA256: file.SHA256,
		}
		for _, link := range s.Incoming(record.Ref) {
			if link.Kind != "media" {
				continue
			}
			owner, _ := s.Get(link.From)
			if owner.Kind == "citation" {
				if slices.ContainsFunc(image.Citations, func(c CaptureCitation) bool { return c.Ref == owner.Ref }) {
					continue
				}
				citation := CaptureCitation{Ref: owner.Ref, Key: treeShareKey(owner)}
				for _, attached := range s.Incoming(owner.Ref) {
					if attached.Kind == "citation" {
						citation.Owners = append(citation.Owners, captureOwner(s, attached.From))
					}
				}
				image.Citations = append(image.Citations, citation)
				continue
			}
			image.Owners = append(image.Owners, captureOwner(s, owner.Ref))
		}
		images = append(images, image)
	}
	return images
}

func captureOwner(s *collection.Snapshot, ref string) CaptureOwner {
	row, _ := s.Get(ref)
	owner := CaptureOwner{Ref: row.Ref, Label: row.Label}
	if row.Date != nil {
		owner.Date = row.Date.Raw
	}
	return owner
}

func treeShareKey(row *collection.Record) string {
	for _, field := range row.Fields {
		if field.Name == "RootsMagic TreeShare anID" && field.Value != "" {
			return field.Value
		}
	}
	return ""
}

func (c CapturedImage) validateIdentity() error {
	id, sha := strings.TrimSpace(c.ImageID), strings.TrimSpace(c.SHA256)
	if id == "" && sha == "" {
		return fmt.Errorf("each evidence capture needs image_id or sha256")
	}
	if sha != "" {
		decoded, err := hex.DecodeString(sha)
		if err != nil || len(decoded) != 32 {
			return fmt.Errorf("capture %q has an invalid SHA-256", id)
		}
	}
	return nil
}

func findCapturedImage(images []CaptureImage, entry CapturedImage) (*CaptureImage, error) {
	if err := entry.validateIdentity(); err != nil {
		return nil, err
	}
	id, sha := strings.TrimSpace(entry.ImageID), strings.TrimSpace(entry.SHA256)
	var match *CaptureImage
	var partial bool
	for i := range images {
		image := &images[i]
		idMatch := id != "" && strings.EqualFold(id, image.ImageID)
		shaMatch := sha != "" && strings.EqualFold(sha, image.SHA256)
		if (id != "" && !idMatch) || (sha != "" && !shaMatch) {
			partial = partial || idMatch || shaMatch
			continue
		}
		if match != nil {
			return nil, fmt.Errorf("capture %q matches both %s and %s; identify the exact original", id, match.Ref, image.Ref)
		}
		match = image
	}
	if match == nil && partial {
		return nil, fmt.Errorf("image ID and original SHA-256 disagree for capture %q", id)
	}
	return match, nil
}

func exactCaptureCitations(citations []CaptureCitation) []string {
	if len(citations) == 0 {
		return nil
	}
	key := citations[0].Key
	refs := make([]string, 0, len(citations))
	for _, citation := range citations {
		if len(citations) > 1 && (key == "" || key != citation.Key) {
			return nil
		}
		refs = append(refs, citation.Ref)
	}
	slices.Sort(refs)
	return refs
}
