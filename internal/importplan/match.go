// Package importplan reconciles local collections through reviewed, tree-bound
// identities. It never writes to Gramps; execution belongs to internal/write.
package importplan

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/identity"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/nativecode"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
)

const mappingVersion = 5

type Candidate struct {
	NameSimilarity    float64  `json:"name_similarity,omitempty"`
	MatchedSourceName string   `json:"matched_source_name,omitempty"`
	MatchedName       string   `json:"matched_name,omitempty"`
	Handle            string   `json:"handle"`
	GrampsID          string   `json:"gramps_id"`
	Name              string   `json:"name"`
	Sex               string   `json:"sex,omitempty"`
	Reasons           []string `json:"reasons"`
	Conflicts         []string `json:"conflicts,omitempty"`
	Birth             string   `json:"birth,omitempty"`
	Death             string   `json:"death,omitempty"`
	Places            []string `json:"places,omitempty"`
	Relatives         []string `json:"relatives,omitempty"`
}
type Match struct {
	Source               string                `json:"source"`
	Kind                 planmodel.Kind        `json:"kind"`
	Label                string                `json:"label"`
	Sex                  string                `json:"sex,omitempty"`
	Birth                string                `json:"birth,omitempty"`
	Death                string                `json:"death,omitempty"`
	Boundary             bool                  `json:"boundary,omitempty"`
	Action               Action                `json:"action"`
	Ref                  string                `json:"ref,omitempty"`
	Candidates           []Candidate           `json:"candidates,omitempty"`
	HiddenOppositeSex    int                   `json:"hidden_opposite_sex,omitempty"`
	Snapshot             resource.Object       `json:"snapshot,omitempty"`
	Fingerprint          string                `json:"fingerprint,omitempty"`
	Preserved            bool                  `json:"preserved,omitempty"`
	Reused               bool                  `json:"reused,omitempty"`
	PrimaryEvents        map[string]string     `json:"primary_events,omitempty"`
	FamilyCandidates     []FamilyCandidate     `json:"family_candidates,omitempty"`
	FamilyChoice         string                `json:"family_choice,omitempty"`
	SupportingCandidates []SupportingCandidate `json:"supporting_candidates,omitempty"`
	SupportingChoice     string                `json:"supporting_choice,omitempty"`
	ReuseCandidates      []ReuseProposal       `json:"reuse_candidates,omitempty"`
}

// Action is the reviewed disposition of one imported record.
type Action string

const (
	ActionUnresolved Action = "unresolved"
	ActionExisting   Action = "existing"
	ActionCreate     Action = "create"
	ActionOmit       Action = "omit"
)

func (a Action) Valid() bool {
	switch a {
	case ActionUnresolved, ActionExisting, ActionCreate, ActionOmit:
		return true
	}
	return false
}

type Mapping struct {
	Version             int                           `json:"version"`
	Server              string                        `json:"server"`
	Tree                string                        `json:"tree"`
	SourceSHA256        string                        `json:"source_sha256"`
	BundleSHA256        string                        `json:"bundle_sha256"`
	Records             []Match                       `json:"records"`
	Previous            *PreviousImport               `json:"previous,omitempty"`
	Comparison          *Comparison                   `json:"comparison,omitempty"`
	IdentityDiagnostics []resource.IdentityDiagnostic `json:"identity_diagnostics,omitempty"`
}
type MatchOptions struct{ CreateUnmatched, DeferBoundaries, IncludeOppositeSex bool }

// addCandidate records a person candidate's native sex. Opposite-sex
// candidates are only counted unless shown.
func (m *Match) addCandidate(c Candidate, person resource.Object, sex string, showOppositeSex bool) {
	c.Sex = nativecode.Gender(person.Str("gender"))
	if sexConflict(sex, c.Sex) {
		if !showOppositeSex {
			m.HiddenOppositeSex++
			return
		}
		c.Conflicts = append(c.Conflicts, "sex differs")
	}
	m.Candidates = append(m.Candidates, c)
}

// identityConflicts lists name or sex disagreements between a source person
// and the live owner of its external identity.
func identityConflicts(hints personHints, owner resource.Object) []string {
	conflicts := []string{}
	compared, agrees := false, false
	targets := personNameVariants(owner)
	for _, source := range hints.names {
		for _, target := range targets {
			if source.loose != "" {
				compared = true
				agrees = agrees || namesResemble(source, target)
			}
		}
	}
	if compared && !agrees {
		conflicts = append(conflicts, "name differs")
	}
	if sexConflict(hints.sex, nativecode.Gender(owner.Str("gender"))) {
		conflicts = append(conflicts, "sex differs")
	}
	return conflicts
}

// namesResemble treats a given name or surname missing on either side as
// agreement; only supplied parts that differ question an identity. Unparsed
// labels compare whole.
func namesResemble(a, b personName) bool {
	parsed := a.given+a.surname != "" && b.given+b.surname != ""
	if parsed && (a.given == "" || b.given == "") {
		a.given, b.given = "?", "?"
	}
	if parsed && (a.surname == "" || b.surname == "") {
		a.surname, b.surname = "?", "?"
	}
	score, _ := comparePersonNames(a, b)
	return score > 0
}

// BundleHash is the SHA-256 of a bundle's json.Marshal encoding, which saved
// mappings and plans record.
func BundleHash(b collection.Bundle) (string, error) {
	data, err := json.Marshal(b)
	if err != nil {
		return "", fmt.Errorf("encode collection bundle: %w", err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(data)), nil
}
func LoadMapping(ctx context.Context, path string) (Mapping, error) {
	data, err := fileinput.Read(ctx, path, fileinput.MaxBufferedInputBytes)
	if err != nil {
		return Mapping{}, err
	}
	var m Mapping
	if err := jsoninput.DecodeStrict(data, &m); err != nil {
		return m, err
	}
	if m.Version != mappingVersion {
		return m, fmt.Errorf("unsupported import mapping version %d (expected %d); rerun import match and review the regenerated identity/source-change template", m.Version, mappingVersion)
	}
	if m.Server == "" || m.Tree == "" || len(m.BundleSHA256) != 64 {
		return m, fmt.Errorf("invalid import mapping")
	}
	for _, record := range m.Records {
		if !record.Kind.Valid() {
			return m, fmt.Errorf("import mapping %s has invalid kind %q; use the canonical singular record kind", record.Source, record.Kind)
		}
		if !record.Action.Valid() {
			return m, fmt.Errorf("import mapping %s has invalid action %q (expected unresolved, existing, create or omit)", record.Source, record.Action)
		}
	}
	if m.Previous != nil {
		for _, target := range m.Previous.Targets {
			if !target.Kind.Valid() {
				return m, fmt.Errorf("prior import target %s has invalid kind %q", target.Source, target.Kind)
			}
		}
	}
	return m, nil
}

// MatchSummary is a mapping's review state: its server, tree and source, whether it is ready to prepare, how many records take each action, those still unresolved, and any comparison with the previous import.
type MatchSummary struct {
	Server              string                        `json:"server"`
	Tree                string                        `json:"tree"`
	SourceSHA256        string                        `json:"source_sha256"`
	Mapping             string                        `json:"mapping,omitempty"`
	Ready               bool                          `json:"ready"`
	Complete            *bool                         `json:"complete,omitempty"`
	Counts              map[Action]int                `json:"counts"`
	Unresolved          []string                      `json:"unresolved"`
	ComparisonAvailable bool                          `json:"comparison_available"`
	IdentityDiagnostics []resource.IdentityDiagnostic `json:"identity_diagnostics,omitempty"`
	Comparison          *Comparison                   `json:"comparison,omitempty"`
}

func (m Mapping) Summary() MatchSummary {
	counts := map[Action]int{}
	unresolved := []string{}
	for _, r := range m.Records {
		counts[r.Action]++
		if r.Action == ActionUnresolved || r.Action == ActionCreate && len(r.SupportingCandidates) > 0 && r.SupportingChoice != "create" {
			unresolved = append(unresolved, r.Source)
		}
	}
	value := MatchSummary{Server: m.Server, Tree: m.Tree, SourceSHA256: m.SourceSHA256, Ready: len(unresolved) == 0, Counts: counts, Unresolved: unresolved, ComparisonAvailable: m.Previous != nil, IdentityDiagnostics: m.IdentityDiagnostics, Comparison: m.Comparison}
	if m.Comparison != nil {
		complete := m.Comparison.Complete
		value.Complete = &complete
		value.Ready = value.Ready && m.Comparison.Complete && len(m.Comparison.RequiredReviews()) == 0
	}
	return value
}

func identityKeys(r collection.Record) []string {
	keys := []string{}
	for _, id := range r.Identities {
		keys = append(keys, r.Kind+"/"+id.Key())
	}
	return keys
}

// newMapping starts an empty mapping of a current-version bundle, bound to
// the client's server and tree.
func newMapping(ctx context.Context, client *gramps.Client, b collection.Bundle) (Mapping, error) {
	if err := b.ValidateVersion(); err != nil {
		return Mapping{}, err
	}
	server, tree, err := endpoint.Binding(ctx, client)
	if err != nil {
		return Mapping{}, err
	}
	bundleHash, err := BundleHash(b)
	if err != nil {
		return Mapping{}, err
	}
	return Mapping{Version: mappingVersion, Server: server, Tree: tree, SourceSHA256: b.Origin.SHA256, BundleSHA256: bundleHash, Records: []Match{}}, nil
}

func MatchCollection(ctx context.Context, client *gramps.Client, b collection.Bundle, prior *planmodel.Reconciliation, opts MatchOptions) (Mapping, error) {
	m, err := newMapping(ctx, client, b)
	if err != nil {
		return Mapping{}, err
	}
	s, err := b.Snapshot()
	if err != nil {
		return m, err
	}
	rm := recordMatcher{origin: b.Origin.SHA256, opts: opts, previous: map[string][]planmodel.ImportIdentity{}, fingerprints: map[string]string{}, counts: map[string]int{}, boundaries: map[string]collection.Boundary{}}
	if prior != nil {
		m.Previous, rm.previous, err = priorIdentities(ctx, *prior, m.Server, m.Tree)
		if err != nil {
			return m, err
		}
	}
	live, err := resource.ReadCollection(ctx, client, "people/", url.Values{"keys": {"handle,gramps_id,gender,primary_name,alternate_names,attribute_list,event_ref_list,birth_ref_index,death_ref_index"}}, 500)
	if err != nil {
		return m, err
	}
	rm.identities = resource.ExternalIdentityIndex(live.Records)
	m.IdentityDiagnostics = rm.identities.Diagnostics
	if err := validateSourceIdentities(s); err != nil {
		return m, err
	}
	rm.names = indexPersonNames(live.Records)
	rm.hints = sourcePersonHints(s, b.Boundaries)
	fingerprints := newContentFingerprinter(ctx, s)
	for _, r := range s.Records {
		if _, ok := resource.Find(r.Kind); ok {
			hash, err := fingerprints.content(r)
			if err != nil {
				return m, err
			}
			rm.fingerprints[r.Ref] = hash
			rm.counts[r.Kind+"/"+rm.fingerprints[r.Ref]]++
		}
	}
	for _, v := range b.Boundaries {
		rm.boundaries[v.Ref] = v
	}
	for _, r := range s.Records {
		if _, ok := resource.Find(r.Kind); !ok {
			continue
		}
		if err := ctx.Err(); err != nil {
			return m, err
		}
		entry, err := rm.match(r)
		if err != nil {
			return m, err
		}
		m.Records = append(m.Records, entry)
	}
	lookup := resource.NewLookup(client)
	if err := surnameYearCandidates(ctx, lookup, rm.names, &m, rm.hints, opts.IncludeOppositeSex); err != nil {
		return m, err
	}
	for i := range m.Records {
		entry := &m.Records[i]
		if opts.CreateUnmatched && entry.Kind == "person" && entry.Action == ActionUnresolved && len(entry.Candidates) == 0 && !entry.Boundary {
			entry.Action = ActionCreate
		}
	}
	if err := bindMatchedTargets(ctx, client, s, &m, prior != nil); err != nil {
		return m, err
	}
	if err := enrichCandidates(ctx, lookup, client, &m, rm.hints, live.Records); err != nil {
		return m, err
	}
	if err := addRelatedCandidates(ctx, client, s, &m); err != nil {
		return m, err
	}
	if m.Previous != nil {
		m.Comparison, err = CompareImports(ctx, client, b, *m.Previous, m.Records)
		if err != nil {
			return m, err
		}
		if err := proposeReuse(ctx, client, s, &m); err != nil {
			return m, err
		}
	}
	return m, nil
}

// priorIdentities indexes a fully applied import's mappings by source record,
// external identity and unique content fingerprint.
func priorIdentities(ctx context.Context, prior planmodel.Reconciliation, server, tree string) (*PreviousImport, map[string][]planmodel.ImportIdentity, error) {
	if prior.Server != server || prior.Tree != tree || prior.Provenance == nil || prior.Completed != len(prior.Steps) || prior.FamiliesCompleted != len(prior.Families) || slices.ContainsFunc(prior.Uploads, func(u planmodel.SavedUpload) bool { return !u.Verified }) {
		return nil, nil, fmt.Errorf("mapping requires a fully applied import plan from this server and tree")
	}
	previousImport, err := previousFromPlan(prior)
	if err != nil {
		return nil, nil, err
	}
	baseline, err := previousImport.Bundle.Snapshot()
	if err != nil {
		return nil, nil, err
	}
	previous := map[string][]planmodel.ImportIdentity{}
	content := map[string][]planmodel.ImportIdentity{}
	fingerprints := newContentFingerprinter(ctx, baseline)
	for _, p := range prior.ImportIdentities() {
		// Fingerprints are derived from the checksummed source baseline,
		// using the same semantic representation as the incoming bundle.
		record, err := baseline.Get(p.Source)
		if err != nil {
			return nil, nil, err
		}
		p.Fingerprint, err = fingerprints.content(*record)
		if err != nil {
			return nil, nil, err
		}
		previous[prior.Provenance.SHA256+"/"+p.Source] = append(previous[prior.Provenance.SHA256+"/"+p.Source], p)
		if p.Fingerprint != "" {
			content[string(p.Kind)+"/content/"+p.Fingerprint] = append(content[string(p.Kind)+"/content/"+p.Fingerprint], p)
		}
		for _, id := range p.Identities {
			key := string(p.Kind) + "/" + identity.ExternalIdentity{Provider: id.Str("provider"), Tree: id.Str("tree"), ID: id.Str("id")}.Key()
			previous[key] = append(previous[key], p)
		}
	}
	for key, mappings := range content {
		if len(mappings) == 1 {
			previous[key] = mappings
		}
	}
	return previousImport, previous, nil
}

// validateSourceIdentities rejects invalid external identities and identities
// shared by several source records.
func validateSourceIdentities(s *collection.Snapshot) error {
	owners := map[string]string{}
	for _, r := range s.Records {
		for _, id := range r.Identities {
			canonical, err := id.Canonical()
			if err != nil {
				return fmt.Errorf("invalid external identity on %s", r.Ref)
			}
			if owner := owners[canonical.Key()]; owner != "" && owner != r.Ref {
				return fmt.Errorf("%s and %s share external identity %s; resolve source duplicates", owner, r.Ref, canonical.Key())
			}
			owners[canonical.Key()] = r.Ref
		}
	}
	return nil
}

// sourcePersonHints collects matching hints for source people, including the
// names recorded for boundary people.
func sourcePersonHints(s *collection.Snapshot, boundaries []collection.Boundary) map[string]personHints {
	hints := map[string]personHints{}
	for _, record := range s.Records {
		if record.Kind == "person" {
			hints[record.Ref] = hintsForPerson(s, record)
		}
	}
	for _, boundary := range boundaries {
		person := hints[boundary.Ref]
		for _, name := range boundary.Names {
			person.names = append(person.names, newPersonName(name.Given, name.Surname))
			if name.Nickname != "" {
				person.names = append(person.names, newPersonName(name.Nickname, name.Surname))
			}
		}
		hints[boundary.Ref] = person
	}
	return hints
}

// recordMatcher holds the indexes used to propose each record's initial match.
type recordMatcher struct {
	origin       string
	opts         MatchOptions
	previous     map[string][]planmodel.ImportIdentity
	identities   *resource.IdentityIndex
	names        *personNameIndex
	hints        map[string]personHints
	fingerprints map[string]string
	counts       map[string]int
	boundaries   map[string]collection.Boundary
}

func (rm recordMatcher) match(r collection.Record) (Match, error) {
	entry := Match{Source: r.Ref, Kind: planmodel.Kind(r.Kind), Label: r.Label, Action: ActionCreate, Fingerprint: rm.fingerprints[r.Ref]}
	outside, isBoundary := rm.boundaries[r.Ref]
	entry.Boundary = isBoundary
	if r.Kind == "person" {
		hints := rm.hints[r.Ref]
		entry.Action, entry.Sex, entry.Birth, entry.Death = ActionUnresolved, hints.sex, hints.dates["birth"], hints.dates["death"]
	}
	if isBoundary && (rm.opts.DeferBoundaries || outside.Reason == "excluded") {
		entry.Action = ActionOmit
	}
	keys, handles := rm.savedIdentityMatches(r, entry.Fingerprint)
	// An external identity owner with a name or sex disagreement stays unresolved as the only candidate unless a previous import chose it.
	var identityConflict []string
	if r.Kind == "person" && entry.Action != ActionOmit {
		ids := []identity.ExternalIdentity{}
		for _, id := range r.Identities {
			ids = append(ids, id.ExternalIdentity)
		}
		owner, err := resource.ResolveExternalIdentities(rm.identities, ids)
		if err != nil {
			return entry, fmt.Errorf("%s: %w", r.Ref, err)
		}
		if owner != nil {
			if !handles[owner.Str("handle")] {
				identityConflict = identityConflicts(rm.hints[r.Ref], owner)
			}
			if len(identityConflict) > 0 {
				entry.Candidates = []Candidate{{Handle: owner.Str("handle"), GrampsID: owner.Str("gramps_id"), Name: resource.NameText(owner.Obj("primary_name")), Sex: nativecode.Gender(owner.Str("gender")), Reasons: []string{"external identity agrees"}, Conflicts: identityConflict}}
			}
			handles[owner.Str("handle")] = true
		}
	}
	if len(handles) > 1 && entry.Action != ActionOmit {
		return entry, fmt.Errorf("%s has conflicting saved or external identities; review the mapping", r.Ref)
	}
	if len(handles) == 1 && entry.Action != ActionOmit && len(identityConflict) == 0 {
		for handle := range handles {
			entry.Ref = handle
		}
		entry.Action, entry.Reused = ActionExisting, true
		for _, key := range keys {
			for _, saved := range rm.previous[key] {
				if saved.Handle == entry.Ref && saved.Fingerprint == entry.Fingerprint && entry.Fingerprint != "" {
					entry.Preserved = true
				}
			}
		}
	} else if r.Kind == "person" && entry.Action != ActionOmit && len(handles) == 0 {
		for _, candidate := range nameCandidates(rm.names, rm.hints[r.Ref].names) {
			person := candidate.person
			name := resource.NameText(person.Obj("primary_name"))
			if name == "" {
				continue
			}
			entry.addCandidate(Candidate{Handle: person.Str("handle"), GrampsID: person.Str("gramps_id"), Name: name, Reasons: []string{candidate.reason}, NameSimilarity: candidate.similarity, MatchedSourceName: candidate.sourceName, MatchedName: candidate.matchedName}, person, rm.hints[r.Ref].sex, rm.opts.IncludeOppositeSex)
		}
	}
	return entry, nil
}

func (rm recordMatcher) savedIdentityMatches(r collection.Record, fingerprint string) ([]string, map[string]bool) {
	keys := append([]string{rm.origin + "/" + r.Ref}, identityKeys(r)...)
	if r.Kind != "person" && fingerprint != "" && rm.counts[r.Kind+"/"+fingerprint] == 1 {
		keys = append(keys, r.Kind+"/content/"+fingerprint)
	}
	handles := map[string]bool{}
	for _, key := range keys {
		for _, saved := range rm.previous[key] {
			if saved.Kind == planmodel.Kind(r.Kind) {
				handles[saved.Handle] = true
			}
		}
	}
	return keys, handles
}

// bindMatchedTargets reads every existing target. After a prior import, a
// missing target becomes unresolved; otherwise matching must be retried.
func bindMatchedTargets(ctx context.Context, client *gramps.Client, s *collection.Snapshot, m *Mapping, hasPrior bool) error {
	groups := map[planmodel.Kind][]string{}
	for _, entry := range m.Records {
		if entry.Action == ActionExisting {
			groups[entry.Kind] = append(groups[entry.Kind], entry.Ref)
		}
	}
	targets, err := readImportTargets(ctx, client, groups)
	if err != nil {
		return err
	}
	for i := range m.Records {
		entry := &m.Records[i]
		if entry.Action != ActionExisting {
			continue
		}
		entry.Snapshot = targets[string(entry.Kind)+"/"+entry.Ref]
		if entry.Snapshot == nil {
			if !hasPrior {
				return fmt.Errorf("matched %s target %s is missing; retry matching", entry.Source, entry.Ref)
			}
			entry.Ref, entry.Action, entry.Reused, entry.Preserved = "", ActionUnresolved, false, false
			continue
		}
		if entry.Kind == "person" {
			check, err := resource.Clone(entry.Snapshot)
			if err != nil {
				return err
			}
			r, _ := s.Get(entry.Source)
			for _, id := range r.Identities {
				if err := resource.AddPersonExternalIdentity(check, id.ExternalIdentity); err != nil {
					return fmt.Errorf("%s: %w", r.Ref, err)
				}
			}
		}
	}
	return nil
}

// addRelatedCandidates attaches family and supporting-record candidates.
func addRelatedCandidates(ctx context.Context, client *gramps.Client, s *collection.Snapshot, m *Mapping) error {
	families, err := findFamilyCandidates(ctx, client, s, m.Records)
	if err != nil {
		return err
	}
	for i := range m.Records {
		entry := &m.Records[i]
		if candidates := families[entry.Source]; len(candidates) > 0 {
			entry.FamilyCandidates = candidates
			entry.Action = ActionUnresolved
		}
	}
	supporting, err := findSupportingCandidates(ctx, client, s, m.Records)
	if err != nil {
		return err
	}
	for i := range m.Records {
		entry := &m.Records[i]
		if candidates := supporting[entry.Source]; len(candidates) > 0 {
			entry.SupportingCandidates = candidates
		}
	}
	return nil
}
func normalized(text string) string { return identity.IdentityText(text) }
