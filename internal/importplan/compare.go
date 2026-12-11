package importplan

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
)

// PreviousImport is a finite comparison baseline, not a chain of prior plans.
// Source records and verified target snapshots serve different purposes: a
// source correction must never be mistaken for an intervening Gramps edit.
type PreviousImport struct {
	Bundle       collection.Bundle `json:"bundle"`
	BundleSHA256 string            `json:"bundle_sha256"`
	Targets      []PreviousTarget  `json:"targets"`
}
type PreviousTarget struct {
	Source   string          `json:"source"`
	Kind     planmodel.Kind  `json:"kind"`
	Handle   string          `json:"handle"`
	Snapshot resource.Object `json:"snapshot"`
}
type ComparisonCandidate struct {
	Source        string            `json:"source"`
	Label         string            `json:"label"`
	Handle        string            `json:"handle,omitempty"`
	TargetChanges []resource.Object `json:"target_changes,omitempty"`
	TargetMissing bool              `json:"target_missing,omitempty"`
	Reuse         *ReuseProposal    `json:"reuse,omitempty"`
}
type SourceChange struct {
	Key            string                `json:"key"`
	State          string                `json:"state"`
	Source         string                `json:"source"`
	Kind           planmodel.Kind        `json:"kind"`
	Label          string                `json:"label"`
	Previous       []ComparisonCandidate `json:"previous,omitempty"`
	SourceChanges  []resource.Object     `json:"source_changes,omitempty"`
	TargetChanges  []resource.Object     `json:"target_changes,omitempty"`
	TargetMissing  bool                  `json:"target_missing,omitempty"`
	ProposedHandle string                `json:"proposed_handle,omitempty"`
	ReviewRequired bool                  `json:"review_required"`
	Effect         string                `json:"effect"`
	Message        string                `json:"message"`
}
type Comparison struct {
	PreviousSHA256  string                    `json:"previous_sha256"`
	SourceSHA256    string                    `json:"source_sha256"`
	Complete        bool                      `json:"complete"`
	Counts          map[string]int            `json:"counts"`
	LinkCorrections []LinkCorrection          `json:"link_corrections,omitempty"`
	Changes         []SourceChange            `json:"changes"`
	Guards          []resource.RecordSnapshot `json:"-"`
}

func (c Comparison) RequiredReviews() []string {
	keys := []string{}
	for _, change := range c.Changes {
		if change.ReviewRequired {
			keys = append(keys, change.Key)
		}
	}
	return keys
}

func (c Comparison) ValidateReview(accept []string) error {
	if missing := unacknowledged(c.RequiredReviews(), accept); len(missing) > 0 {
		return fmt.Errorf("source-change review required for %s; inspect comparison.changes in import prepare --dry-run, review mapping actions, then acknowledge each intended additive/preserve effect with --accept-change KEY; review comparison.link_corrections and select exact --correct-link keys for guarded link corrections; scalar changes require dedicated commands", strings.Join(missing, ", "))
	}
	if !c.Complete {
		return fmt.Errorf("source comparison is incomplete; re-extract a complete bundle and resolve its diagnostics before preparing")
	}
	return nil
}

func previousFromPlan(ctx context.Context, plan planmodel.Reconciliation, server, tree string) (*PreviousImport, *collection.Snapshot, map[string][]planmodel.ImportIdentity, error) {
	if plan.Server != server || plan.Tree != tree || plan.Provenance == nil || plan.Completed != len(plan.Steps) || plan.FamiliesCompleted != len(plan.Families) || slices.ContainsFunc(plan.Uploads, func(u planmodel.SavedUpload) bool { return !u.Verified }) {
		return nil, nil, nil, fmt.Errorf("mapping requires a fully applied import plan from this server and tree")
	}
	p := plan.Provenance
	current := p.Baseline != nil && p.Baseline.Version == collection.BundleVersion && p.SHA256 == p.Baseline.Origin.SHA256
	if current {
		baselineHash, err := BundleHash(*p.Baseline)
		if err != nil {
			return nil, nil, nil, err
		}
		current = p.BaselineSHA256 == baselineHash
	}
	if !current {
		return nil, nil, nil, fmt.Errorf("applied import plan lacks a current source comparison baseline; older compact baselines omitted event-reference metadata; preserve any execution/recovery state and re-extract the retained original to establish a reviewed baseline")
	}
	baseline, err := p.Baseline.Snapshot()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("invalid prior source baseline: %w", err)
	}
	stored := map[string]resource.Object{}
	for _, guard := range plan.Guards {
		stored[guard.Type.Singular+"/"+guard.Record.Str("handle")] = guard.Record
	}
	for _, step := range plan.Steps {
		stored[step.Type.Singular+"/"+step.After.Str("handle")] = step.Stored
	}
	for _, family := range plan.Families {
		stored["family/"+family.After.Str("handle")] = family.Stored
	}
	previous := &PreviousImport{Bundle: *p.Baseline, BundleSHA256: p.BaselineSHA256, Targets: []PreviousTarget{}}
	identities := plan.ImportIdentities()
	for _, mapping := range identities {
		snapshot := stored[string(mapping.Kind)+"/"+mapping.Handle]
		if snapshot == nil {
			return nil, nil, nil, fmt.Errorf("prior import has no verified target snapshot for %s (%s %s); inspect the applied plan before comparing", mapping.Source, mapping.Kind, mapping.Handle)
		}
		previous.Targets = append(previous.Targets, PreviousTarget{Source: mapping.Source, Kind: mapping.Kind, Handle: mapping.Handle, Snapshot: snapshot})
	}
	if err := previous.validateSelection(); err != nil {
		return nil, nil, nil, err
	}
	mappings, err := priorIdentities(ctx, baseline, identities)
	if err != nil {
		return nil, nil, nil, err
	}
	return previous, baseline, mappings, nil
}

// ComparisonBaseline retains interpreted content and ownership, not unused
// thumbnails, opaque native IDs or duplicate binary/XML payloads. Applied
// plans are saved after every step; embedding the full raw export would make
// each recovery checkpoint unnecessarily expensive. Originals stay unchanged.
func ComparisonBaseline(b collection.Bundle) (collection.Bundle, error) {
	b.Tables = nil
	data, err := json.Marshal(b)
	if err != nil {
		return collection.Bundle{}, err
	}
	var baseline collection.Bundle
	if err := jsoninput.Decode(data, &baseline); err != nil {
		return baseline, err
	}
	for i := range baseline.Records {
		baseline.Records[i].Raw = collection.Row(comparisonRow(baseline.Records[i].Raw))
	}
	for i := range baseline.Boundaries {
		baseline.Boundaries[i].Person.Raw = collection.Row(comparisonRow(baseline.Boundaries[i].Person.Raw))
	}
	for i := range baseline.Links {
		baseline.Links[i].Raw = collection.Row(comparisonRow(baseline.Links[i].Raw))
	}
	return baseline, nil
}

type sourceComparison struct {
	old, current *collection.Snapshot
	pairs        map[string]string // current -> previous; weak pairs are review suggestions only
	reverse      map[string]string
	strong       map[string]bool
	oldTargets   map[string]PreviousTarget
	matches      map[string]Match
	contents     map[*collection.Snapshot]map[string]string // each record's content token
}

// CompareImports aligns proven identities/content before considering unique
// structural candidates. Structural alignment never approves Gramps identity
// reuse: changed events remain explicit possible replacements for review.
func CompareImports(ctx context.Context, client *gramps.Client, b collection.Bundle, previous PreviousImport, matches []Match) (*Comparison, error) {
	if err := b.ValidateVersion(); err != nil {
		return nil, err
	}
	old, err := previous.comparisonSnapshot()
	if err != nil {
		return nil, err
	}
	current, err := b.Snapshot()
	if err != nil {
		return nil, err
	}
	return compareImports(ctx, client, b, old, current, previous.Targets, matches)
}

func compareImports(ctx context.Context, client *gramps.Client, b collection.Bundle, old, current *collection.Snapshot, previousTargets []PreviousTarget, matches []Match) (*Comparison, error) {
	p, err := newSourceComparison(old, current, previousTargets, matches)
	if err != nil {
		return nil, err
	}
	if err := p.align(ctx); err != nil {
		return nil, err
	}
	live, err := readLiveTargets(ctx, client, previousTargets, matches)
	if err != nil {
		return nil, err
	}
	targets := &comparisonTargets{previous: p.oldTargets, live: live, guards: []resource.RecordSnapshot{}, guarded: map[string]bool{}}
	report := &Comparison{PreviousSHA256: p.old.Origin.SHA256, SourceSHA256: p.current.Origin.SHA256, Complete: p.current.Complete && p.old.Complete, Counts: map[string]int{}, Changes: []SourceChange{}}
	ambiguousOld := map[string]bool{}
	selected := map[string]bool{}
	for _, ref := range b.Selected {
		selected[ref] = true
	}
	oldGroups := p.groups(p.old, func(s *collection.Snapshot, r collection.Record) []string { return []string{p.structuralKey(s, r)} })
	for _, r := range p.current.Records {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		change, err := p.compareCurrent(r, selected, oldGroups, ambiguousOld, targets)
		if err != nil {
			return nil, err
		}
		report.Counts[change.State]++
		if change.State != "unchanged" {
			report.Changes = append(report.Changes, change)
		}
	}
	covered := map[string]bool{}
	for _, ref := range b.Selected {
		if previous := p.pairs[ref]; previous != "" {
			covered[previous] = true
		}
	}
	for _, r := range p.old.Records {
		if p.reverse[r.Ref] != "" || ambiguousOld[r.Ref] {
			continue
		}
		change, err := p.compareAbsent(r, covered, targets)
		if err != nil {
			return nil, err
		}
		report.Counts[change.State]++
		report.Changes = append(report.Changes, change)
	}
	for i, change := range report.Changes {
		report.Changes[i].Key = change.State + ":" + change.Source
	}
	report.Guards = targets.guards
	report.LinkCorrections = p.linkCorrections(b, live)
	slices.SortFunc(report.Changes, func(a, b SourceChange) int { return strings.Compare(a.Key, b.Key) })
	return report, nil
}

func (previous PreviousImport) comparisonSnapshot() (*collection.Snapshot, error) {
	if previous.Bundle.Version != collection.BundleVersion {
		return nil, fmt.Errorf("source comparison baseline version %d lacks current association semantics; re-extract the retained original and establish a reviewed baseline; preserve any execution/recovery state", previous.Bundle.Version)
	}
	previousHash, err := BundleHash(previous.Bundle)
	if err != nil {
		return nil, err
	}
	if previous.BundleSHA256 != previousHash {
		return nil, errInvalidComparisonBaseline
	}
	if err := previous.validateSelection(); err != nil {
		return nil, err
	}
	return previous.Bundle.Snapshot()
}

var errInvalidComparisonBaseline = errors.New("invalid source comparison baseline; regenerate the mapping from its fully applied import plan")

func (previous PreviousImport) validateSelection() error {
	if len(previous.Bundle.Selected) == 0 {
		return errInvalidComparisonBaseline
	}
	return nil
}

func newSourceComparison(old, current *collection.Snapshot, previousTargets []PreviousTarget, matches []Match) (*sourceComparison, error) {
	p, err := comparisonOf(old, current)
	if err != nil {
		return nil, err
	}
	for _, target := range previousTargets {
		record, recordErr := old.Get(target.Source)
		validKind := target.Kind.Valid()
		if recordErr != nil || !validKind || record.Kind != string(target.Kind) || target.Handle == "" || target.Snapshot == nil || target.Snapshot.Str("handle") != target.Handle || p.oldTargets[target.Source].Handle != "" {
			return nil, fmt.Errorf("invalid prior target snapshot for %s", target.Source)
		}
		p.oldTargets[target.Source] = target
	}
	for _, match := range matches {
		p.matches[match.Source] = match
	}
	return p, nil
}

// comparisonOf starts an unpaired comparison of two snapshots, encoding each
// record's content token once.
func comparisonOf(old, current *collection.Snapshot) (*sourceComparison, error) {
	p := &sourceComparison{old: old, current: current, pairs: map[string]string{}, reverse: map[string]string{}, strong: map[string]bool{}, oldTargets: map[string]PreviousTarget{}, matches: map[string]Match{}, contents: map[*collection.Snapshot]map[string]string{}}
	for _, snapshot := range []*collection.Snapshot{old, current} {
		p.contents[snapshot] = make(map[string]string, len(snapshot.Records))
		for _, r := range snapshot.Records {
			hash, err := fingerprintHash(r.Ref, []any{r.Kind, r.Label, comparisonRow(r.Raw), r.Fields, r.Date, typedContent(r)})
			if err != nil {
				return nil, err
			}
			p.contents[snapshot][r.Ref] = r.Kind + "/content/" + hash
		}
	}
	return p, nil
}

// align pairs current with previous records, strongest evidence first.
func (p *sourceComparison) align(ctx context.Context) error {
	// Numeric IDs have meaning only within identical source bytes.
	if p.old.Origin.SHA256 == p.current.Origin.SHA256 {
		for _, r := range p.current.Records {
			if prior, err := p.old.Get(r.Ref); err == nil && prior.Kind == r.Kind {
				p.pair(r.Ref, prior.Ref, true)
			}
		}
	}
	p.pairUnique(func(s *collection.Snapshot, r collection.Record) []string { return identityKeys(r) }, true)
	// An explicit/reused mapping identifies the previous target. This includes
	// manual supporting-record decisions; a structural suggestion alone never
	// produces such a mapping. Names alone do not approve person identity.
	p.pairUnique(func(s *collection.Snapshot, r collection.Record) []string {
		if s == p.old {
			if target, ok := p.oldTargets[r.Ref]; ok {
				return []string{r.Kind + "/target/" + target.Handle}
			}
		} else if match := p.matches[r.Ref]; match.Action == ActionExisting && match.Ref != "" {
			return []string{r.Kind + "/target/" + match.Ref}
		}
		return nil
	}, true)
	if err := p.pairFingerprints(ctx); err != nil {
		return err
	}
	p.pairUnique(func(_ *collection.Snapshot, r collection.Record) []string {
		if locator := treeShareKey(&r); locator != "" {
			return []string{r.Kind + "/locator/" + locator}
		}
		return nil
	}, false)
	// Compact baselines normalize text BLOBs and discard export-only counters.
	// Compare that same semantic representation before structural guesses, so
	// unchanged alternate names/evidence do not become ambiguous merely because
	// their native payload encoding differs. This still approves no target reuse.
	semantic := map[*collection.Snapshot]map[string]string{p.old: {}, p.current: {}}
	for _, snapshot := range []*collection.Snapshot{p.old, p.current} {
		for _, record := range snapshot.Records {
			if record.Kind == "person" || snapshot == p.old && p.reverse[record.Ref] != "" || snapshot == p.current && p.pairs[record.Ref] != "" {
				continue
			}
			content, err := p.content(snapshot, record)
			if err != nil {
				return fmt.Errorf("compare semantic content %s: %w", record.Ref, err)
			}
			data, err := json.Marshal(content)
			if err != nil {
				return err
			}
			semantic[snapshot][record.Ref] = fmt.Sprintf("%s/semantic/%x", record.Kind, sha256.Sum256(data))
		}
	}
	p.pairUnique(func(s *collection.Snapshot, r collection.Record) []string {
		if key := semantic[s][r.Ref]; key != "" {
			return []string{key}
		}
		return nil
	}, false)
	for {
		count := len(p.pairs)
		p.pairUnique(func(s *collection.Snapshot, r collection.Record) []string { return []string{p.structuralKey(s, r)} }, false)
		if len(p.pairs) == count {
			break
		}
	}
	return nil
}

func (p *sourceComparison) pairFingerprints(ctx context.Context) error {
	fingerprints := map[*collection.Snapshot]*contentFingerprinter{p.old: newContentFingerprinter(ctx, p.old), p.current: newContentFingerprinter(ctx, p.current)}
	var fingerprintErr error
	p.pairUnique(func(s *collection.Snapshot, r collection.Record) []string {
		if fingerprintErr != nil || r.Kind == "person" { // Equal names/content never prove person identity.
			return nil
		}
		var hash string
		hash, fingerprintErr = fingerprints[s].content(r)
		if fingerprintErr != nil || hash == "" {
			return nil
		}
		return []string{r.Kind + "/content/" + hash}
	}, true)
	if fingerprintErr != nil {
		return fingerprintErr
	}
	return ctx.Err()
}

// readLiveTargets reads every previous target, reusing the matched live
// snapshots. Missing records are absent from the result.
func readLiveTargets(ctx context.Context, client *gramps.Client, targets []PreviousTarget, matches []Match) (map[string]resource.Object, error) {
	live := map[string]resource.Object{}
	for _, match := range matches {
		if match.Action == ActionExisting && match.Snapshot != nil {
			live[string(match.Kind)+"/"+match.Snapshot.Str("handle")] = match.Snapshot
		}
	}
	groups := map[planmodel.Kind][]string{}
	for _, target := range targets {
		if _, found := live[string(target.Kind)+"/"+target.Handle]; !found {
			groups[target.Kind] = append(groups[target.Kind], target.Handle)
		}
	}
	remaining, err := readImportTargets(ctx, client, groups)
	if err != nil {
		return nil, err
	}
	for key, record := range remaining {
		live[key] = record
	}
	return live, nil
}

// comparisonTargets compares previous Gramps targets with their live records,
// guarding each live record read.
type comparisonTargets struct {
	previous map[string]PreviousTarget
	live     map[string]resource.Object
	guards   []resource.RecordSnapshot
	guarded  map[string]bool
}

func (t *comparisonTargets) read(change *SourceChange, ref string) error {
	target, ok := t.previous[ref]
	if !ok {
		return nil
	}
	// Every previous target was read; missing records are nil.
	key := string(target.Kind) + "/" + target.Handle
	stored := t.live[key]
	if stored == nil {
		change.TargetMissing, change.ReviewRequired = true, true
		change.Message += "; the previous Gramps target is missing: review replacement identity or deliberate recreation; live-only evidence cannot be recovered from this export"
		return nil
	}
	var compareErr error
	change.TargetChanges, compareErr = nativeChanges(target.Snapshot, stored)
	if compareErr != nil {
		return fmt.Errorf("compare target %s: %w", key, compareErr)
	}
	if !t.guarded[key] {
		t.guards = append(t.guards, resource.RecordSnapshot{Type: target.Kind.Type(), Record: stored})
		t.guarded[key] = true
	}
	return nil
}

// compareCurrent classifies an incoming record against its paired or
// structurally similar previous records.
func (p *sourceComparison) compareCurrent(r collection.Record, selected map[string]bool, oldGroups map[string][]string, ambiguousOld map[string]bool, targets *comparisonTargets) (SourceChange, error) {
	change := SourceChange{Source: r.Ref, Kind: planmodel.Kind(r.Kind), Label: r.Label, State: "added", Effect: "add", Message: "New source record; creation/attachments still follow its reviewed mapping."}
	if ref := p.pairs[r.Ref]; ref != "" {
		return p.comparePaired(r, selected, ref, targets, change)
	}
	if candidates := oldGroups[p.structuralKey(p.current, r)]; len(candidates) > 0 {
		change.State, change.ReviewRequired, change.Effect = "ambiguous", true, p.effect(r.Ref)
		change.Message = "Several prior/current records share this ownership context; no replacement identity is approved. Review the candidates and mapping actions; acknowledging retains prior records and accepts only the displayed additive/preserve effect."
		for _, ref := range candidates {
			prior, _ := p.old.Get(ref)
			candidate := p.candidate(*prior)
			targetChange := SourceChange{}
			if err := targets.read(&targetChange, ref); err != nil {
				return change, err
			}
			candidate.TargetChanges, candidate.TargetMissing = targetChange.TargetChanges, targetChange.TargetMissing
			change.Previous = append(change.Previous, candidate)
			ambiguousOld[ref] = true
		}
	}
	return change, nil
}

// comparePaired compares content and live targets after source identity was paired.
func (p *sourceComparison) comparePaired(r collection.Record, selected map[string]bool, ref string, targets *comparisonTargets, change SourceChange) (SourceChange, error) {
	prior, _ := p.old.Get(ref)
	change.Previous = []ComparisonCandidate{p.candidate(*prior)}
	before, err := p.content(p.old, *prior)
	if err != nil {
		return change, fmt.Errorf("compare previous %s: %w", ref, err)
	}
	after, err := p.content(p.current, r)
	if err != nil {
		return change, fmt.Errorf("compare incoming %s: %w", r.Ref, err)
	}
	change.SourceChanges = resource.Changes(before, after)
	change.State, change.Effect, change.Message = "unchanged", "preserve", "Source content is unchanged; preserve current Gramps research."
	if len(change.SourceChanges) > 0 {
		change.State, change.ReviewRequired = "source_changed", true
		if !p.strong[r.Ref] {
			change.State = "possible_replacement"
		}
		change.Effect = p.effect(r.Ref)
		change.Message = "Source content changed; " + effectMessage(change.Effect) + ". Review comparison.link_corrections for explicit guarded link changes; use dedicated commands for scalar corrections."
		if additiveLinksOnly(change.SourceChanges) {
			change.State, change.ReviewRequired = "source_extended", false
		}
	}
	if !p.strong[r.Ref] && p.oldTargets[ref].Handle != "" && p.matches[r.Ref].Action == ActionCreate {
		change.State, change.ReviewRequired, change.Effect = "possible_replacement", true, "append"
		change.Message = "A structurally similar prior record exists, but identity is not proved; the proposed mapping adds a separate record. Review reuse versus a new/alternate claim before acknowledging."
	}
	if r.Kind == "person" && !selected[r.Ref] {
		change.State, change.ReviewRequired, change.Effect = "outside_selection", false, "retain"
		change.SourceChanges = nil
		change.Message = "This person is a boundary outside the new selection; missing branch evidence cannot establish source corrections or removals."
	}
	if err := targets.read(&change, ref); err != nil {
		return change, err
	}
	if match := p.matches[r.Ref]; match.Action == ActionExisting && match.Ref != "" && p.oldTargets[ref].Handle != "" && match.Ref != p.oldTargets[ref].Handle {
		change.State, change.ReviewRequired, change.Effect = "target_reassigned", true, p.effect(r.Ref)
		change.ProposedHandle = match.Ref
		change.Message = "The reviewed mapping points this source record at a different Gramps target; inspect both identities and their evidence before acknowledging. The prior target is retained; " + effectMessage(change.Effect) + "."
	}
	if change.TargetMissing && change.State == "unchanged" {
		change.State = "target_missing"
	} else if len(change.TargetChanges) > 0 && change.State == "unchanged" {
		change.State = "live_changed"
	}
	return change, nil
}

// compareAbsent reports a previous record missing from the current selection.
func (p *sourceComparison) compareAbsent(r collection.Record, covered map[string]bool, targets *comparisonTargets) (SourceChange, error) {
	change := SourceChange{State: "source_absent", Source: r.Ref, Kind: planmodel.Kind(r.Kind), Label: r.Label, Previous: []ComparisonCandidate{p.candidate(r)}, ReviewRequired: true, Effect: "retain", Message: "Previously selected source record is absent from this selection. Absence is not proof of deletion; retain its Gramps record and links. Confirm the intended selection; use dedicated commands for deliberate removals."}
	if r.Kind != "person" && !p.hasCoveredOwner(r.Ref, covered, map[string]bool{}) {
		change.State, change.ReviewRequired = "outside_selection", false
		change.Message = "Its previous owners are outside the comparable person selection; no deletion or removal can be inferred."
	}
	if err := targets.read(&change, r.Ref); err != nil {
		return change, err
	}
	return change, nil
}

func (p *sourceComparison) pair(current, old string, strong bool) {
	if p.pairs[current] == "" && p.reverse[old] == "" {
		p.pairs[current], p.reverse[old], p.strong[current] = old, current, strong
	}
}
func (p *sourceComparison) groups(s *collection.Snapshot, keys func(*collection.Snapshot, collection.Record) []string) map[string][]string {
	groups := map[string][]string{}
	for _, r := range s.Records {
		if s == p.old && p.reverse[r.Ref] != "" || s == p.current && p.pairs[r.Ref] != "" {
			continue
		}
		for _, key := range keys(s, r) {
			if key != "" && !slices.Contains(groups[key], r.Ref) {
				groups[key] = append(groups[key], r.Ref)
			}
		}
	}
	return groups
}
func (p *sourceComparison) pairUnique(keys func(*collection.Snapshot, collection.Record) []string, strong bool) {
	old, current := p.groups(p.old, keys), p.groups(p.current, keys)
	ordered := []string{}
	for key := range current {
		ordered = append(ordered, key)
	}
	slices.Sort(ordered)
	for _, key := range ordered {
		if len(current[key]) == 1 && len(old[key]) == 1 {
			p.pair(current[key][0], old[key][0], strong)
		}
	}
}
func (p *sourceComparison) token(s *collection.Snapshot, ref string) string {
	if s == p.old && p.reverse[ref] != "" {
		return ref
	}
	if s == p.current && p.pairs[ref] != "" {
		return p.pairs[ref]
	}
	if content, ok := p.contents[s][ref]; ok {
		return content
	}
	return "missing/" + ref
}
func (p *sourceComparison) structuralKey(s *collection.Snapshot, r collection.Record) string {
	owners := []string{}
	for _, link := range s.Incoming(r.Ref) {
		owners = append(owners, link.Kind+"/"+p.token(s, link.From))
	}
	if r.Kind == "family" {
		for _, link := range s.Outgoing(r.Ref) {
			if link.Kind == "child" {
				owners = append(owners, "child/"+p.token(s, link.To))
			}
		}
	}
	slices.Sort(owners)
	label := ""
	if r.Kind == "event" {
		label = strings.ToLower(r.Label)
	}
	// Quoting every string keeps this in-memory grouping key unambiguous.
	return fmt.Sprintf("%q", []any{r.Kind, label, owners})
}
func (p *sourceComparison) candidate(r collection.Record) ComparisonCandidate {
	return ComparisonCandidate{Source: r.Ref, Label: r.Label, Handle: p.oldTargets[r.Ref].Handle}
}
func (p *sourceComparison) content(s *collection.Snapshot, r collection.Record) (resource.Object, error) {
	links := []string{}
	incoming := []collection.Link{}
	for _, link := range s.Incoming(r.Ref) {
		if slices.Contains([]string{"event", "citation", "media", "note", "name", "attribute", "address", "association", "url"}, link.Kind) {
			incoming = append(incoming, link)
		}
	}
	for _, link := range slices.Concat(incoming, s.Outgoing(r.Ref)) {
		data, err := json.Marshal([]any{p.token(s, link.From), link.Kind, p.token(s, link.To), linkMetadata(link)})
		if err != nil {
			return nil, fmt.Errorf("encode link from %s to %s: %w", link.From, link.To, err)
		}
		links = append(links, string(data))
	}
	slices.Sort(links)
	value := resource.Object{"label": r.Label, "raw": comparisonRow(r.Raw), "fields": r.Fields, "date": r.Date, "links": links}
	maps.Copy(value, typedContent(r))
	if r.Kind == "media" {
		if file, ok := s.MediaFile(r.Ref); ok {
			value["original"] = resource.Object{"sha256": file.SHA256, "bytes": file.Bytes, "mime": file.MIME}
		}
	}
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var normalized resource.Object
	err = jsoninput.Decode(data, &normalized)
	return normalized, err
}

// typedContent returns a record's typed values by their JSON keys. GEDCOM and
// Gramps XML keep these facts only there and in native sources that
// comparisons skip, so every content comparison includes them. A media
// folder is a storage location, not content, as the native folder column is.
func typedContent(r collection.Record) resource.Object {
	typed := resource.Object{"private": r.Private}
	for key, value := range map[string]any{
		"name": r.Name, "person": r.Person, "event": r.Event, "place": r.Place, "address": r.Address, "family": r.Family, "repository": r.Repository,
		"citation": r.Citation, "note": r.Note, "attribute": r.Attribute, "association": r.Association, "url": r.URL,
	} {
		if !reflect.ValueOf(value).IsNil() {
			typed[key] = value
		}
	}
	if r.Media != nil {
		media := *r.Media
		media.Folder = ""
		typed["media"] = media
	}
	if len(r.Evidence) > 0 {
		typed["evidence"] = r.Evidence
	}
	return typed
}

// linkMetadata returns a link's compared metadata: its native row, reduced
// as comparisonRow reduces it, and its typed reference facts.
func linkMetadata(l collection.Link) resource.Object {
	metadata := comparisonRow(l.Raw)
	if l.Private != nil {
		metadata["private"] = *l.Private
	}
	for key, value := range map[string]any{"event": l.Event, "child": l.Child, "media": l.Media, "citation": l.Citation, "repository": l.Repository} {
		if !reflect.ValueOf(value).IsNil() {
			metadata[key] = value
		}
	}
	return metadata
}
func comparisonRow(row collection.Row) resource.Object {
	object := resource.Object{}
	for key, value := range row {
		lower := strings.ToLower(key)
		if strings.HasSuffix(lower, "id") || slices.Contains([]string{"editdate", "modified", "utcmoddate", "mediapath", "sortdate", "thumbnail", "flags", "color", "relate1", "relate2", "bookmark", "gedcom", "grampsxml", "eventtype"}, lower) {
			continue
		}
		if blob, ok := value.(collection.Blob); ok {
			if slices.Contains([]string{"note", "actualtext", "comments", "description", "details"}, lower) {
				value = row.Text(key)
			} else {
				value = fmt.Sprintf("blob sha256:%x", sha256.Sum256([]byte(blob.Base64)))
			}
		}
		object[key] = value
	}
	return object
}
func nativeChanges(before, after resource.Object) ([]resource.Object, error) {
	left, err := withoutVolatile(before)
	if err != nil {
		return nil, err
	}
	right, err := withoutVolatile(after)
	if err != nil {
		return nil, err
	}
	return resource.Changes(left, right), nil
}
func (p *sourceComparison) effect(ref string) string {
	switch p.matches[ref].Action {
	case ActionCreate:
		return "append"
	case ActionExisting:
		return "preserve_and_attach"
	case ActionOmit:
		return "omit_incoming"
	default:
		if record, err := p.current.Get(ref); err == nil && slices.Contains([]string{"name", "attribute", "address", "association", "url", "source_template"}, record.Kind) {
			return "append_owned_evidence"
		}
		return "unresolved"
	}
}
func effectMessage(effect string) string {
	switch effect {
	case "append":
		return "the proposed mapping creates a separate record and retains the previous record/primary selection"
	case "preserve_and_attach":
		return "the proposed mapping keeps stored facts and appends incoming evidence/links; it does not correct the stored date, title or other scalar facts"
	case "omit_incoming":
		return "the proposed mapping omits this incoming record and retains existing Gramps facts"
	case "append_owned_evidence":
		return "incoming names/links/template evidence follow their reviewed owner's additive conversion; existing names and evidence are retained"
	default:
		return "the identity mapping is unresolved and must be reviewed"
	}
}
func additiveLinksOnly(changes []resource.Object) bool {
	for _, change := range changes {
		if change.Str("field") != "links" {
			return false
		}
		old, _ := change["from"].([]any)
		current, _ := change["to"].([]any)
		if len(current) <= len(old) {
			return false
		}
		for _, link := range old {
			if !slices.Contains(current, link) {
				return false
			}
		}
	}
	return len(changes) > 0
}
func (p *sourceComparison) hasCoveredOwner(ref string, covered, visited map[string]bool) bool {
	if covered[ref] {
		return true
	}
	if visited[ref] {
		return false
	}
	visited[ref] = true
	r, _ := p.old.Get(ref)
	if r != nil && r.Kind == "person" {
		return false
	}
	for _, link := range p.old.Incoming(ref) {
		if p.hasCoveredOwner(link.From, covered, visited) {
			return true
		}
	}
	if r != nil && r.Kind == "family" {
		for _, link := range p.old.Outgoing(ref) {
			if covered[link.To] {
				return true
			}
		}
	}
	return false
}
