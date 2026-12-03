package importplan

import (
	"context"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
)

// EvidenceReview is an independently reviewed annotation of one exact bundle.
// It adds evidence in the import plan without changing the source baseline.
type EvidenceReview struct {
	BundleSHA256 string                      `json:"bundle_sha256"`
	Citations    map[string]ReviewedCitation `json:"citations,omitempty"`
	Media        map[string]ReviewedMedia    `json:"media,omitempty"`
}

type ReviewedCitation struct {
	Page         string   `json:"page,omitempty"`
	OriginalURL  string   `json:"original_url,omitempty"`
	SameDocument []string `json:"same_document,omitempty"`
}

type ReviewedMedia struct {
	Title       string `json:"title"`
	Date        string `json:"date"`
	Provenance  string `json:"provenance"`
	OriginalURL string `json:"original_url,omitempty"`
	Transcript  string `json:"transcript,omitempty"`
}

// parseMetadata validates the media fields shared by captures and reviewed plans.
// A capture can leave a field blank while it is still being researched.
func (m ReviewedMedia) parseMetadata() (map[string]any, error) {
	date, err := dates.ParseDate(m.Date)
	if err != nil {
		return nil, err
	}
	if err := resource.ValidateOriginalURL(m.OriginalURL); err != nil {
		return nil, err
	}
	return date, nil
}

func (e *EvidenceReview) aliases(bundleHash string) (map[string]string, error) {
	aliases := map[string]string{}
	if e == nil {
		return aliases, nil
	}
	if e.BundleSHA256 != bundleHash {
		return nil, fmt.Errorf("reviewed evidence does not belong to this bundle")
	}
	for _, owner := range slices.Sorted(maps.Keys(e.Citations)) {
		for _, ref := range e.Citations[owner].SameDocument {
			if _, isOwner := e.Citations[ref]; isOwner || aliases[ref] != "" {
				return nil, fmt.Errorf("citation %s is in overlapping reviewed document groups", ref)
			}
			aliases[ref] = owner
		}
	}
	return aliases, nil
}

func previousCitationTargets(mapping Mapping) map[string]string {
	if mapping.Previous == nil || mapping.Previous.Bundle.Origin.SHA256 != mapping.SourceSHA256 {
		return nil
	}
	targets := map[string]string{}
	for _, target := range mapping.Previous.Targets {
		if target.Kind == "citation" {
			targets[target.Source] = target.Handle
		}
	}
	return targets
}

// shareCitation admits a repeated native target only for a reviewed group or
// an identity already shared in the verified baseline of this same snapshot.
func (p *planner) shareCitation(prior map[string]string, previous string, current Match) bool {
	if current.Kind != "citation" {
		return false
	}
	left, right := p.citationRepresentative(previous), p.citationRepresentative(current.Source)
	if left == right {
		return true
	}
	if prior[previous] != current.Ref || prior[current.Source] != current.Ref {
		return false
	}
	// A same-snapshot rematch can find exact repeats inside a previously
	// reviewed group. Join the representatives so both groups survive.
	p.citationAliases[right] = left
	return true
}

func (p *planner) citationRepresentative(ref string) string {
	for p.citationAliases[ref] != "" {
		ref = p.citationAliases[ref]
	}
	return ref
}

func (p *planner) reviewEvidence() error {
	evidence := p.options.Evidence
	if evidence != nil {
		p.reviewedCitations = map[string]resource.Object{}
		for _, ref := range slices.Sorted(maps.Keys(evidence.Citations)) {
			if err := p.reviewCitation(ref, evidence.Citations[ref]); err != nil {
				return err
			}
		}
		for _, ref := range slices.Sorted(maps.Keys(evidence.Media)) {
			match := p.matches[ref]
			if match == nil || match.Kind != "media" || match.Action != ActionCreate {
				return fmt.Errorf("reviewed media %s must map to a new media record", ref)
			}
		}
	}
	for ref := range p.citationAliases {
		owner := p.citationRepresentative(ref)
		p.citationAliases[ref] = owner
		p.aliases[ref] = p.aliases[owner]
	}
	return nil
}

func (p *planner) reviewCitation(ref string, review ReviewedCitation) error {
	match := p.matches[ref]
	if match == nil || match.Kind != "citation" || match.Action == ActionOmit {
		return fmt.Errorf("reviewed citation %s must map to a retained citation", ref)
	}
	record, _ := p.s.Get(ref)
	input, err := p.citation(*record)
	if err != nil {
		return err
	}
	for _, other := range review.SameDocument {
		if err := p.checkDocumentMember(match, input, other); err != nil {
			return err
		}
	}
	if match.Action == ActionExisting {
		if review.Page != "" || review.OriginalURL != "" || len(review.SameDocument) == 0 {
			return fmt.Errorf("reviewed citation %s reuses a live record; supply only its shared source citations", ref)
		}
		return nil
	}
	if strings.TrimSpace(review.Page) == "" {
		return fmt.Errorf("reviewed citation %s needs a document locator", ref)
	}
	input["page"] = review.Page
	if err := resource.SetOriginalURL(input, review.OriginalURL); err != nil {
		return fmt.Errorf("reviewed citation %s: %w", ref, err)
	}
	p.reviewedCitations[ref] = input
	return nil
}

func (p *planner) checkDocumentMember(owner *Match, input resource.Object, ref string) error {
	member := p.matches[ref]
	if member == nil || member.Kind != "citation" || member.Action != owner.Action || member.Ref != owner.Ref {
		return fmt.Errorf("reviewed document group %s and %s must create one citation or reuse the same citation", owner.Source, ref)
	}
	record, _ := p.s.Get(ref)
	other, err := p.citation(*record)
	if err != nil {
		return err
	}
	for _, field := range []string{"source_handle", "date", "confidence", "private"} {
		if !reflect.DeepEqual(input[field], other[field]) || field == "source_handle" && input.Str(field) == "" {
			return fmt.Errorf("reviewed document group %s and %s has incompatible citation field %s", owner.Source, ref, field)
		}
	}
	return nil
}

func (p *planner) applyMediaReview(ctx context.Context, record collection.Record, op *planmodel.Operation) error {
	if p.options.Evidence == nil {
		return nil
	}
	review, ok := p.options.Evidence.Media[record.Ref]
	if !ok {
		return nil
	}
	if strings.TrimSpace(review.Title) == "" || strings.TrimSpace(review.Date) == "" || strings.TrimSpace(review.Provenance) == "" {
		return fmt.Errorf("reviewed media needs a title, date (or text qualification), and provenance")
	}
	date, err := review.parseMetadata()
	if err != nil {
		return err
	}
	op.Input["desc"], op.Input["date"] = review.Title, date
	if err := resource.SetAttribute(op.Input, resource.NewAttribute(resource.Media, resource.ProvenanceAttribute, review.Provenance)); err != nil {
		return err
	}
	if review.OriginalURL != "" {
		if err := resource.SetAttribute(op.Input, resource.NewAttribute(resource.Media, resource.OriginalURLAttribute, review.OriginalURL)); err != nil {
			return err
		}
	}
	if strings.TrimSpace(review.Transcript) != "" {
		input := resource.Object{
			"type": "Transcript", "format": 1, "private": record.Private,
			"text": resource.Object{"string": review.Transcript},
		}
		return p.addOwnedNote(ctx, record.Ref, OperationKey(record.Ref)+"_transcript", input)
	}
	return nil
}
