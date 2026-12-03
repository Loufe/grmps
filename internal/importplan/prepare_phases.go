package importplan

import (
	"context"
	"fmt"
	"net/url"
	"slices"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/identity"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
)

func Prepare(ctx context.Context, client *gramps.Client, b collection.Bundle, m Mapping, opts PrepareOptions) (Prepared, error) {
	result := Prepared{Issues: []Issue{}, FamilyCandidates: map[string][]FamilyCandidate{}, SupportingCandidates: map[string][]SupportingCandidate{}}
	if err := b.ValidateVersion(); err != nil {
		return result, err
	}
	for _, record := range m.Records {
		if len(record.FamilyCandidates) > 0 {
			result.FamilyCandidates[record.Source] = record.FamilyCandidates
		}
		if len(record.SupportingCandidates) > 0 {
			result.SupportingCandidates[record.Source] = record.SupportingCandidates
		}
	}
	server, tree, err := endpoint.Binding(ctx, client)
	if err != nil {
		return result, err
	}
	bundleHash, err := BundleHash(b)
	if err != nil {
		return result, err
	}
	if m.Version != mappingVersion || m.Server != server || m.Tree != tree || m.SourceSHA256 != b.Origin.SHA256 || m.BundleSHA256 != bundleHash {
		return result, fmt.Errorf("mapping does not belong to this bundle, server and tree")
	}
	s, err := b.Snapshot()
	if err != nil {
		return result, err
	}
	// Resolution binds references and snapshots on the mapping records it
	// returns; it must never rewrite the caller's reviewed mapping.
	if m.Records, err = cloneMatches(m.Records); err != nil {
		return result, err
	}
	p := planner{client: client, b: b, s: s, matches: map[string]*Match{}, aliases: map[string]string{}, namePaths: map[string]string{}, notes: map[string]bool{}, options: opts, issues: []Issue{}, operations: []planmodel.Operation{}}
	lookup := resource.NewPlanningLookup(client)
	p.lookup = lookup
	resolveErr := p.resolveMapping(ctx, &m)
	result.IdentityDiagnostics = m.IdentityDiagnostics
	if resolveErr != nil {
		return result, resolveErr
	}
	if err := result.compare(ctx, client, b, m); err != nil {
		return result, err
	}
	m.Comparison = result.Comparison
	result.FamilyCandidates, err = findFamilyCandidates(ctx, client, s, m.Records)
	if err != nil {
		return result, err
	}
	if err := reviewFamilyCreation(m.Records, result.FamilyCandidates); err != nil {
		return result, err
	}
	result.SupportingCandidates, err = findSupportingCandidates(ctx, client, s, m.Records)
	if err != nil {
		return result, err
	}
	// Plan the displayed append effects before checking acknowledgements so
	// an unresolved preview can expose the same stable hash as its approval.
	// PrepareLoadedCollection still requires every source-change review before saving.
	if err := reviewSupportingCreation(m, result.SupportingCandidates); err != nil {
		return result, err
	}
	if err := p.loadBaseline(m); err != nil {
		return result, err
	}
	if err := p.prepareCorrections(m, &result); err != nil {
		return result, err
	}
	if err := p.selectPrimaryEvents(); err != nil {
		return result, err
	}
	if err := p.convertBundle(ctx); err != nil {
		return result, err
	}
	// Keep derived note identities in the same durable plan. Exact snapshot
	// re-imports reuse them alongside their owning records.
	result.Operations = p.operations
	result.Issues = p.issues
	result.Mappings = m.Records
	result.CitationAliases = p.citationAliases
	result.Guards, err = lookup.Originals()
	if err != nil {
		return result, err
	}
	if result.Comparison != nil {
		result.Guards = append(result.Guards, result.Comparison.Guards...)
	}
	return result, nil
}

// cloneMatches copies mapping records through their saved encoding, which
// owns every snapshot, candidate and nested list.
func cloneMatches(records []Match) ([]Match, error) {
	data, err := resource.Encode(records)
	if err != nil {
		return nil, err
	}
	var out []Match
	if err := jsoninput.Decode(data, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (p *planner) resolveMapping(ctx context.Context, m *Mapping) error {
	m.IdentityDiagnostics = nil
	var err error
	if p.citationAliases, err = p.options.Evidence.aliases(m.BundleSHA256); err != nil {
		return err
	}
	if err := p.resolveMappedTargets(ctx, m.Records); err != nil {
		return err
	}
	if err := p.groupRepeatedCitations(m.Records); err != nil {
		return err
	}
	people, err := resource.ReadCollection(ctx, p.client, "people/", url.Values{"keys": {"handle,attribute_list"}}, 500)
	if err != nil {
		return err
	}
	identityIndex := resource.ExternalIdentityIndex(people.Records)
	m.IdentityDiagnostics = identityIndex.Diagnostics
	claimedIdentities := map[string]string{}
	used := map[string]string{}
	previousCitations := previousCitationTargets(*m)
	boundaries := map[string]bool{}
	for _, boundary := range p.b.Boundaries {
		boundaries[boundary.Ref] = true
	}
	for i := range m.Records {
		r := &m.Records[i]
		source, err := p.s.Get(r.Source)
		if err != nil || source.Kind != string(r.Kind) {
			return fmt.Errorf("invalid mapping source %s", r.Source)
		}
		if _, exists := p.matches[r.Source]; exists {
			return fmt.Errorf("duplicate mapping %s", r.Source)
		}
		if r.Boundary != boundaries[r.Source] {
			return fmt.Errorf("mapping %s boundary flag differs from the bundle; regenerate the mapping", r.Source)
		}
		p.matches[r.Source] = r
		if err := p.resolveMatch(ctx, r); err != nil {
			return err
		}
		if r.Action == ActionExisting {
			key := string(r.Kind) + "/" + r.Ref
			if previous := used[key]; previous != "" {
				if !p.shareCitation(previousCitations, previous, *r) {
					return fmt.Errorf("%s and %s map to the same target; resolve the duplicate explicitly", previous, r.Source)
				}
			} else {
				used[key] = r.Source
			}
		}

		if source.Kind == "person" && r.Action != ActionOmit {
			ids := []identity.ExternalIdentity{}
			for _, id := range source.Identities {
				identity := id.ExternalIdentity
				if owner := claimedIdentities[identity.Key()]; owner != "" && owner != r.Source {
					return fmt.Errorf("%s and %s share external identity; resolve source duplicates", owner, r.Source)
				}
				claimedIdentities[identity.Key()] = r.Source
				ids = append(ids, identity)
			}
			owner, err := resource.ResolveExternalIdentities(identityIndex, ids)
			if err != nil {
				return err
			}
			if owner != nil && (r.Action != ActionExisting || owner.Str("handle") != r.Ref) {
				return fmt.Errorf("%s external identity already belongs to person %s; review mapping", r.Source, owner.Str("handle"))
			}
		}
		if r.Action != ActionOmit {
			p.aliases[r.Source] = "$" + OperationKey(r.Source)
		}
	}
	for _, r := range p.s.Records {
		if _, ok := resource.Find(r.Kind); ok {
			if p.matches[r.Ref] == nil {
				return fmt.Errorf("missing mapping %s", r.Ref)
			}
		}
	}

	return p.reviewEvidence()
}

func (p *planner) resolveMappedTargets(ctx context.Context, matches []Match) error {
	groups := map[string][]string{}
	for _, match := range matches {
		if match.Action != ActionExisting {
			continue
		}
		kind, ok := resource.Find(string(match.Kind))
		if !ok {
			return fmt.Errorf("invalid mapping kind %s", match.Kind)
		}
		groups[kind.Name] = append(groups[kind.Name], match.Ref)
	}
	for _, kind := range resource.Types {
		if err := p.lookup.Resolve(ctx, kind, groups[kind.Name]); err != nil {
			return err
		}
	}
	return nil
}

func (p *planner) resolveMatch(ctx context.Context, r *Match) error {
	switch r.Action {
	case ActionCreate:
		if r.Boundary {
			return fmt.Errorf("boundary %s cannot be created; select it into the bundle first", r.Source)
		}
		if r.Ref != "" {
			return fmt.Errorf("create mapping %s has an existing reference", r.Source)
		}
	case ActionExisting:
		if r.Ref == "" {
			return fmt.Errorf("existing mapping %s requires ref", r.Source)
		}
		current, err := p.lookup.Find(ctx, r.Kind.Type(), r.Ref)
		if err != nil {
			return err
		}
		if r.Kind == "family" && r.Snapshot == nil {
			for _, candidate := range r.FamilyCandidates {
				if candidate.Handle == current.Str("handle") {
					r.Snapshot = candidate.Record
					break
				}
			}
		}
		if supportingKind(r.Kind) && r.Snapshot == nil {
			for _, candidate := range r.SupportingCandidates {
				if candidate.Handle == current.Str("handle") {
					r.Snapshot = candidate.Record
					break
				}
			}
		}
		for _, candidate := range r.ReuseCandidates {
			if candidate.Handle != current.Str("handle") {
				continue
			}
			if r.Snapshot == nil {
				r.Snapshot = candidate.Record
			}
			if err := guardReuseContext(ctx, p.lookup, candidate); err != nil {
				return err
			}
		}
		if r.Snapshot != nil && !sameSnapshot(r.Snapshot, current) {
			return fmt.Errorf("mapped %s changed after matching; regenerate and review the mapping", r.Source)
		}
		r.Snapshot = current
		r.Ref = current.Str("handle")
	case ActionOmit:
		if r.Ref != "" {
			return fmt.Errorf("omit mapping %s has an existing reference", r.Source)
		}
	default:
		return fmt.Errorf("unresolved mapping %s; choose existing with ref, create, or omit", r.Source)
	}
	return nil
}

func (p *planner) loadBaseline(m Mapping) error {
	var err error
	p.previousSnapshots = map[string]resource.Object{}
	p.previousSources = map[string]string{}
	p.retainedUnset = map[string]map[string]bool{}
	if m.Previous == nil {
		return nil
	}
	p.previousCollection, err = m.Previous.Bundle.Snapshot()
	if err != nil {
		return err
	}
	byHandle := map[string]resource.Object{}
	sources := map[string]string{}
	for _, target := range m.Previous.Targets {
		byHandle[string(target.Kind)+"/"+target.Handle] = target.Snapshot
		sources[string(target.Kind)+"/"+target.Handle] = target.Source
	}
	peopleByHandle := map[string]*Match{}
	previousCitations := previousCitationTargets(m)
	for _, match := range p.matches {
		if match.Action == ActionExisting {
			p.previousSnapshots[match.Source] = byHandle[string(match.Kind)+"/"+match.Ref]
			p.previousSources[match.Source] = sources[string(match.Kind)+"/"+match.Ref]
			if match.Kind == "citation" && previousCitations[match.Source] == match.Ref {
				p.previousSources[match.Source] = match.Source
			}
			if match.Kind == "person" {
				peopleByHandle[match.Ref] = match
			}
		}
	}
	// A primary is deliberately cleared only when the verified import set
	// it and it is now unset; a never-set primary can still be filled.
	for _, target := range m.Previous.Targets {
		match := peopleByHandle[target.Handle]
		if target.Kind != "person" || match == nil {
			continue
		}
		for _, link := range p.previousCollection.Outgoing(target.Source) {
			if link.Kind != "event" {
				continue
			}
			event, err := p.previousCollection.Get(link.To)
			if err != nil {
				return err
			}
			kind := collection.VitalKind(event.Label)
			if kind != "birth" && kind != "death" {
				continue
			}
			if was := target.Snapshot.Str(kind + "_ref_index"); was != "" && was != "-1" && match.Snapshot.Str(kind+"_ref_index") == "-1" {
				if p.retainedUnset[match.Source] == nil {
					p.retainedUnset[match.Source] = map[string]bool{}
				}
				p.retainedUnset[match.Source][kind] = true
			}
		}
	}

	return nil
}

func (p *planner) prepareCorrections(m Mapping, result *Prepared) error {
	p.correctedParents = map[string]bool{}
	if m.Previous != nil && len(p.options.CorrectLinks) > 0 {
		comparison := result.Comparison
		if err := comparison.validateCorrections(p.options.CorrectLinks); err != nil {
			return err
		}
		for _, correction := range comparison.LinkCorrections {
			if slices.Contains(p.options.CorrectLinks, correction.Key) {
				result.Corrections = append(result.Corrections, correction)
				if correction.Kind == "parent" {
					p.correctedParents[correction.Owner+"/"+correction.Field] = true
				}
			}
		}
	} else if len(p.options.CorrectLinks) > 0 {
		return fmt.Errorf("--correct-link requires a prior applied source baseline")
	}

	return nil
}

func (p *planner) convertBundle(ctx context.Context) error {
	for _, d := range p.b.Diagnostics {
		if d.Severity != "info" {
			p.issue("source_"+d.Code, d.Ref, d.Message)
		}
	}
	if !p.b.Complete && len(p.b.Diagnostics) == 0 {
		p.issue("incomplete", "bundle", "selection is incomplete")
	}
	// All record identities are declared before evidence attachments. Reused
	// records keep their facts; only append operations can extend their evidence.
	for _, r := range p.s.Records {
		match := p.matches[r.Ref]
		if match == nil || match.Action == ActionOmit || p.citationAliases[r.Ref] != "" {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		op, err := p.declareRecord(ctx, r, match)
		if err != nil {
			return fmt.Errorf("%s: %w", r.Ref, err)
		}
		if op != nil {
			p.operations = append(p.operations, *op)
		}
	}
	for _, r := range p.b.Records {
		if p.aliases[r.Ref] != "" {
			if err := p.recordNotes(ctx, r); err != nil {
				return err
			}
		}
	}
	for _, link := range p.b.Links {
		if err := p.attach(ctx, link); err != nil {
			return err
		}
	}

	return nil
}

func (p *planner) declareRecord(ctx context.Context, r collection.Record, match *Match) (*planmodel.Operation, error) {
	op := planmodel.Operation{Type: r.Kind, Key: OperationKey(r.Ref), Input: resource.Object{}}
	if match.Action == ActionExisting {
		op.Ref = match.Ref
	}
	if match.Boundary {
		return &op, nil
	}
	if err := p.declareInput(ctx, r, match, &op); err != nil {
		return nil, err
	}
	return &op, nil
}

// declareInput fills an operation with its kind's planned fields.
func (p *planner) declareInput(ctx context.Context, r collection.Record, match *Match, op *planmodel.Operation) error {
	create := match.Action == ActionCreate
	var err error
	switch r.Kind {
	case "person":
		op.Input, op.Names, err = p.person(ctx, r, match)
	case "family":
		op.Family, err = p.family(r, match)
		if create {
			op.Input = resource.Object{"private": r.Private}
			if r.Family != nil {
				op.Input["type"] = r.Family.Type
			}
		}
	case "place":
		if create {
			op.Input = p.place(r)
		}
	case "source":
		if create {
			op.Input = p.source(r)
		}
		op.RepositoryRefs = p.repositoryRefs(r)
	case "citation":
		if create {
			op.Input = p.reviewedCitations[r.Ref]
			if op.Input == nil {
				op.Input, err = p.citation(r)
			}
		}
	case "event":
		if create {
			op.Input, err = p.event(r)
		} else {
			op.Input, err = p.existingEvent(r, match)
		}
	case "media":
		if create {
			op.Input, op.Upload, err = p.media(ctx, r)
			if err == nil {
				err = p.applyMediaReview(ctx, r, op)
			}
		} else {
			err = p.verifyExistingMedia(ctx, r, match)
		}
	case "note":
		if create {
			op.Input = noteInput(r)
		}
	case "repository":
		if create {
			op.Input = p.repository(r)
		}
	}
	return err
}

func (p *planner) place(r collection.Record) resource.Object {
	input := resource.Object{"title": r.Label, "name": resource.Object{"value": incomingPlaceName(r)}, "private": r.Private}
	if place := r.Place; place != nil {
		if place.Type != "" {
			input["place_type"] = place.Type
		}
		if place.Latitude != "" || place.Longitude != "" {
			input["lat"], input["long"] = place.Latitude, place.Longitude
		}
		p.unconverted(r.Ref, "place", "", place.Unconverted)
	}
	var parents []any
	for _, l := range p.s.Outgoing(r.Ref) {
		if l.Kind == "parent_place" && p.aliases[l.To] != "" {
			parents = append(parents, map[string]any{"ref": p.aliases[l.To]})
		}
	}
	if len(parents) != 0 {
		input["placeref_list"] = parents
	}
	return input
}

func noteInput(r collection.Record) resource.Object {
	kind := r.Note.Type
	if kind == "" {
		kind = "General"
	}
	return resource.Object{"text": resource.Object{"string": r.Note.Text}, "type": kind, "private": r.Private}
}

func (p *Prepared) compare(ctx context.Context, client *gramps.Client, b collection.Bundle, m Mapping) error {
	if m.Previous == nil {
		return nil
	}
	p.comparisonAttempted = true
	var err error
	p.Comparison, err = CompareImports(ctx, client, b, *m.Previous, m.Records)
	return err
}
