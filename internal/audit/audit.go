// Package audit inspects evidence quality and retains content-bound review dispositions.
package audit

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"maps"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
)

// AuditOptions selects evidence records, never a mutation or a repair plan.
type AuditOptions struct {
	Subjects []string
	Sources  []string
	All      bool
	Rules    []string
	Limit    int
	// Summary omits individual findings while retaining counts and coverage.
	Summary bool
	// Accepted hides reviewed findings whose recorded content is unchanged.
	Accepted *AuditAcceptance
	// ShowAccepted returns accepted findings, marked with their review.
	ShowAccepted bool
}

func (o AuditOptions) Validate() error {
	if o.ShowAccepted && o.Accepted == nil {
		return fault.InvalidInput(fmt.Errorf("--show-accepted requires --accepted FILE"))
	}
	if o.All == (len(o.Subjects)+len(o.Sources) > 0) {
		return fault.InvalidInput(fmt.Errorf("choose --all or one or more --subject/--source scopes"))
	}
	for _, value := range o.Subjects {
		name, ref, ok := strings.Cut(value, ":")
		kind, found := resource.Find(name)
		if !ok || !found || !auditKind(kind) || ref == "" {
			return fault.InvalidInput(fmt.Errorf("--subject needs person|family|event|citation|source|media|note:ID"))
		}
		if _, _, err := resource.ParseTarget(value); err != nil {
			return err
		}
	}
	for _, ref := range o.Sources {
		if _, _, err := resource.ParseTarget("source:" + ref); err != nil {
			return err
		}
	}
	for _, id := range o.Rules {
		if err := checkRuleID(RuleID(id)); err != nil {
			return err
		}
	}
	return nil
}

func auditKind(kind resource.Type) bool {
	return slices.Contains([]resource.Type{resource.People, resource.Families, resource.Events, resource.Citations, resource.Sources, resource.Media, resource.Notes}, kind)
}

type auditData struct {
	records map[string]resource.RecordSnapshot
	inspect map[string]bool
	owners  map[string][]resource.Reference
	roots   map[string]bool
	// byType lists the inspected keys of each collection in key order;
	// indexOwners builds it once every inspected record has been read.
	byType map[string][]string
	// Built on first use, after every audited record has been read.
	sourceIDs, noteKeys map[string]string
}

func newAuditData() *auditData {
	return &auditData{records: map[string]resource.RecordSnapshot{}, inspect: map[string]bool{}, owners: map[string][]resource.Reference{}, roots: map[string]bool{}}
}

func auditKey(kind resource.Type, handle string) string { return kind.Name + "/" + handle }

func (d *auditData) add(kind resource.Type, record resource.Object, inspect bool) {
	key := auditKey(kind, record.Str("handle"))
	d.records[key] = resource.RecordSnapshot{Type: kind, Record: record}
	if inspect {
		d.inspect[key] = true
	}
}

func (d *auditData) get(kind resource.Type, handle string) resource.Object {
	return d.records[auditKey(kind, handle)].Record
}

// Reader owns invocation-scoped native reads. Each Evidence call builds its
// own audit scope and report; sharing reads never shares selected records.
type Reader struct {
	client *gramps.Client
	lookup *resource.Lookup
}

func NewReader(client *gramps.Client) *Reader {
	return &Reader{client: client, lookup: resource.NewLookup(client)}
}

func (r *Reader) Lookup() *resource.Lookup { return r.lookup }

// Evidence reads full native records and a stable transaction boundary.
// Scope expansion follows evidence, including a person's directly linked
// families, but never recursively selects relatives or a source's other users.
// Media citation owners are read as context for shared transcription coverage.
func (r *Reader) Evidence(ctx context.Context, options AuditOptions) (Report, error) {
	result, _, err := r.evidence(ctx, options)
	return result, err
}

// ReportScope is what an audit inspected: the whole tree, or the selected records it started from (a summary counts them instead), and whether the scope was read completely.
type ReportScope struct {
	All       bool          `json:"all"`
	Roots     []RecordLabel `json:"roots,omitzero"`
	RootCount *int          `json:"root_count,omitempty"`
	Complete  bool          `json:"complete"`
}

// evidence returns the Evidence result and its listed findings.
func (r *Reader) evidence(ctx context.Context, options AuditOptions) (Report, []AuditFinding, error) {
	if err := options.Validate(); err != nil {
		return Report{}, nil, err
	}
	client, lookup := r.client, r.lookup
	meta, err := endpoint.ServerMetadata(ctx, client)
	if err != nil {
		return Report{}, nil, err
	}
	d := newAuditData()
	var boundary string
	roots := []RecordLabel{}
	if options.All {
		boundary, err = d.readTree(ctx, client)
	} else {
		boundary, roots, err = d.readScope(ctx, client, lookup, options)
	}
	if err != nil {
		return Report{}, nil, err
	}
	if err := d.indexOwners(); err != nil {
		return Report{}, nil, err
	}
	if err := d.readMediaContext(ctx, lookup, options); err != nil {
		return Report{}, nil, err
	}
	if err := d.readImportDateOwners(ctx, lookup, options); err != nil {
		return Report{}, nil, err
	}
	result, findings, err := d.report(options)
	if err != nil {
		return Report{}, nil, err
	}
	if options.Summary {
		result.Records = nil
	} else if err := d.annotateTasks(ctx, lookup, options.All, findings); err != nil {
		return Report{}, nil, err
	}
	after, err := resource.TransactionBoundary(ctx, client)
	if err != nil {
		return Report{}, nil, err
	}
	if boundary != after {
		return Report{}, nil, resource.BoundaryConflict("evidence audit", boundary, after)
	}
	result.Tree, result.Transaction = meta.Obj("database"), boundary
	result.Scope = ReportScope{All: options.All, Roots: roots, Complete: true}
	if options.Summary {
		count := len(roots)
		result.Scope.Roots, result.Scope.RootCount = nil, &count
	}
	return result, findings, nil
}

// RecheckResult is a fresh audit's report on requested findings.
type RecheckResult struct {
	// Findings are the reported ones, in request order without repeats.
	Findings []AuditFinding
	// Missing are the requested IDs the audit does not report.
	Missing     []string
	Transaction string
}

// Recheck audits scope afresh, without acceptance filtering, truncation or
// summary, and looks up the findings named by ids. Request order is kept
// because callers persist it.
func (r *Reader) Recheck(ctx context.Context, scope AuditOptions, ids []string) (RecheckResult, error) {
	scope.Limit, scope.Summary, scope.Accepted, scope.ShowAccepted = 0, false, nil, false
	result, findings, err := r.evidence(ctx, scope)
	if err != nil {
		return RecheckResult{}, err
	}
	recheck := requestedFindings(findings, ids)
	recheck.Transaction = result.Transaction
	return recheck, nil
}

// requestedFindings selects the findings named by ids in request order,
// once each, and lists the IDs not found.
func requestedFindings(findings []AuditFinding, ids []string) RecheckResult {
	current := make(map[string]AuditFinding, len(findings))
	for _, finding := range findings {
		current[finding.ID] = finding
	}
	result, seen := RecheckResult{Findings: []AuditFinding{}, Missing: []string{}}, map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		if finding, ok := current[id]; ok {
			result.Findings = append(result.Findings, finding)
		} else {
			result.Missing = append(result.Missing, id)
		}
	}
	return result
}

// readTree inspects every audited record type from one tree snapshot.
func (d *auditData) readTree(ctx context.Context, client *gramps.Client) (string, error) {
	fingerprint, records, err := resource.SnapshotTree(ctx, client)
	if err != nil {
		return "", err
	}
	for _, snapshot := range records {
		d.add(snapshot.Type, snapshot.Record, auditKind(snapshot.Type))
	}
	return fingerprint.Transaction, nil
}

// readScope inspects the selected subjects and sources, each source's
// citations, and the evidence they reference.
func (d *auditData) readScope(ctx context.Context, client *gramps.Client, lookup *resource.Lookup, options AuditOptions) (string, []RecordLabel, error) {
	boundary, err := resource.TransactionBoundary(ctx, client)
	if err != nil {
		return "", nil, err
	}
	roots := []RecordLabel{}
	refs := slices.Clone(options.Subjects)
	for _, source := range options.Sources {
		refs = append(refs, "source:"+source)
	}
	for _, ref := range refs {
		kind, record, err := lookup.Target(ctx, ref)
		if err != nil {
			return "", nil, err
		}
		key := auditKey(kind, record.Str("handle"))
		if d.roots[key] {
			continue
		}
		d.roots[key] = true
		d.add(kind, record, true)
		roots = append(roots, auditRecord(kind, record))
		if kind == resource.Sources {
			if err := d.readSourceCitations(ctx, lookup, kind, record.Str("handle")); err != nil {
				return "", nil, err
			}
		}
	}
	if err := d.expand(ctx, lookup); err != nil {
		return "", nil, err
	}
	return boundary, roots, nil
}

func (d *auditData) readSourceCitations(ctx context.Context, lookup *resource.Lookup, kind resource.Type, handle string) error {
	incoming, err := lookup.Incoming(ctx, kind, handle)
	if err != nil {
		return err
	}
	if err := lookup.BatchReferences(ctx, incoming); err != nil {
		return err
	}
	for _, owner := range incoming {
		if owner.Type != resource.Citations {
			continue
		}
		citation, err := lookup.ByHandle(ctx, owner.Type, owner.Handle)
		if err != nil {
			return err
		}
		d.add(owner.Type, citation, true)
	}
	return nil
}

// readMediaContext reads exact image owners and their notes as context,
// without expanding their profiles or a source's other media. Source owners
// supply metadata context only when that rule is selected.
func (d *auditData) readMediaContext(ctx context.Context, lookup *resource.Lookup, options AuditOptions) error {
	metadataRule := slices.ContainsFunc(selectRules(options.Rules), func(rule auditRule) bool { return rule.mediaSources })
	for snapshot := range d.inspected(resource.Media) {
		handle := snapshot.Record.Str("handle")
		key := auditKey(resource.Media, handle)
		incoming := d.owners[key]
		if !options.All || len(incoming) == 0 {
			var err error
			if incoming, err = lookup.Incoming(ctx, resource.Media, handle); err != nil {
				return err
			}
			d.owners[key] = incoming
		}
		if !options.All {
			if err := d.readMediaOwners(ctx, lookup, handle, incoming, metadataRule); err != nil {
				return err
			}
		}
	}
	return nil
}

// readImportDateOwners reads every owner of an inspected import-date note in a
// scoped audit, whose records hold only the scope's side of each link. A
// note's owners decide whether it only repeats their dates.
func (d *auditData) readImportDateOwners(ctx context.Context, lookup *resource.Lookup, options AuditOptions) error {
	if options.All || !slices.ContainsFunc(selectRules(options.Rules), func(rule auditRule) bool { return rule.noteOwners }) {
		return nil
	}
	for snapshot := range d.inspected(resource.Notes) {
		text := strings.TrimSpace(snapshot.Record.Obj("text").Str("string"))
		if !strings.HasPrefix(text, collection.OriginalDatePrefix) {
			continue
		}
		handle := snapshot.Record.Str("handle")
		incoming, err := lookup.Incoming(ctx, resource.Notes, handle)
		if err != nil {
			return err
		}
		if err := lookup.BatchReferences(ctx, incoming); err != nil {
			return err
		}
		for _, owner := range incoming {
			if d.get(owner.Type, owner.Handle) != nil {
				continue
			}
			record, err := lookup.ByHandle(ctx, owner.Type, owner.Handle)
			if err != nil {
				return err
			}
			d.add(owner.Type, record, false)
		}
		d.owners[auditKey(resource.Notes, handle)] = incoming
	}
	return nil
}

// readMediaOwners reads a medium's citation (and, for metadata review,
// source) owners with their notes and the citations' sources.
func (d *auditData) readMediaOwners(ctx context.Context, lookup *resource.Lookup, handle string, incoming []resource.Reference, metadataRule bool) error {
	linked := []resource.Reference{}
	for _, owner := range incoming {
		if owner.Type == resource.Citations || owner.Type == resource.Sources && metadataRule {
			linked = append(linked, owner)
		}
	}
	if err := lookup.BatchReferences(ctx, linked); err != nil {
		return err
	}
	notes := []string{}
	sources := []string{}
	for _, owner := range linked {
		record, err := lookup.ByHandle(ctx, owner.Type, owner.Handle)
		if err != nil {
			return err
		}
		if len(resource.ReferenceLocations(record, resource.Media, handle)) == 0 {
			return fault.Conflict(errors.New("media backlink changed during audit; repeat inspection"))
		}
		d.add(owner.Type, record, false)
		notes = append(notes, resource.HandleValues(record, "note_list")...)
		if owner.Type == resource.Citations && metadataRule {
			sources = append(sources, record.Str("source_handle"))
		}
	}
	// Source identity distinguishes a collection title from a locator;
	// reading it does not select its other notes, images or users.
	if err := d.readContext(ctx, lookup, resource.Sources, sources); err != nil {
		return err
	}
	return d.readContext(ctx, lookup, resource.Notes, notes)
}

// readContext reads records as context for audited ones, without inspecting
// them.
func (d *auditData) readContext(ctx context.Context, lookup *resource.Lookup, kind resource.Type, handles []string) error {
	if err := lookup.Batch(ctx, kind, handles); err != nil {
		return err
	}
	for _, handle := range slices.Compact(slices.Sorted(slices.Values(handles))) {
		if handle == "" {
			continue
		}
		record, err := lookup.ByHandle(ctx, kind, handle)
		if err != nil {
			return err
		}
		d.add(kind, record, false)
	}
	return nil
}

// auditNeighbors visits the records an audit scope expands to from an
// audited record: its evidence (events, citations, sources, notes and media)
// and, for a person, its families, including LDS ordinance families.
func auditNeighbors(snapshot resource.RecordSnapshot, visit func(resource.Type, string)) error {
	// Family memberships are reciprocal plain handle lists, outside the
	// note/citation/tag lists accepted by generic reference edits.
	if snapshot.Type == resource.People {
		for _, field := range []string{"family_list", "parent_family_list"} {
			for _, handle := range resource.HandleValues(snapshot.Record, field) {
				visit(resource.Families, handle)
			}
		}
	}
	return resource.VisitReferences(snapshot.Record, resource.Type{}, func(kind resource.Type, handle string) error {
		if slices.Contains([]resource.Type{resource.Events, resource.Citations, resource.Sources, resource.Notes, resource.Media}, kind) || snapshot.Type == resource.People && kind == resource.Families {
			visit(kind, handle)
		}
		return nil
	})
}

// expand inspects the neighbors of inspected records until none is unread,
// visiting each round's newly read records in key order.
func (d *auditData) expand(ctx context.Context, lookup *resource.Lookup) error {
	visit := slices.Sorted(maps.Keys(d.inspect))
	for {
		pending := []resource.Reference{}
		queued := map[string]bool{}
		queue := func(kind resource.Type, handle string) {
			if key := auditKey(kind, handle); !queued[key] && d.get(kind, handle) == nil {
				queued[key] = true
				pending = append(pending, resource.Reference{Type: kind, Handle: handle})
			}
		}
		for _, key := range visit {
			if err := auditNeighbors(d.records[key], queue); err != nil {
				return err
			}
		}
		if len(pending) == 0 {
			return nil
		}
		if err := lookup.BatchReferences(ctx, pending); err != nil {
			return err
		}
		visit = visit[:0]
		for _, ref := range pending {
			record, err := lookup.ByHandle(ctx, ref.Type, ref.Handle)
			if err != nil {
				return err
			}
			d.add(ref.Type, record, true)
			visit = append(visit, auditKey(ref.Type, record.Str("handle")))
		}
		slices.Sort(visit)
	}
}

// indexOwners indexes every record's owners and the inspected records by
// collection.
func (d *auditData) indexOwners() error {
	d.byType = map[string][]string{}
	for _, key := range slices.Sorted(maps.Keys(d.records)) {
		snapshot := d.records[key]
		if d.inspect[key] {
			d.byType[snapshot.Type.Name] = append(d.byType[snapshot.Type.Name], key)
		}
		owner := resource.Reference{Type: snapshot.Type, Handle: snapshot.Record.Str("handle")}
		if err := resource.VisitReferences(snapshot.Record, resource.Type{}, func(kind resource.Type, handle string) error {
			// Owners are visited one at a time, so a repeat can only be the last entry.
			target := auditKey(kind, handle)
			if refs := d.owners[target]; len(refs) == 0 || refs[len(refs)-1].Type.Name != owner.Type.Name || refs[len(refs)-1].Handle != owner.Handle {
				d.owners[target] = append(refs, owner)
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

// inspected yields the inspected records of types, or of every collection, in
// key order.
func (d *auditData) inspected(types ...resource.Type) iter.Seq[resource.RecordSnapshot] {
	return func(yield func(resource.RecordSnapshot) bool) {
		for _, name := range slices.Sorted(maps.Keys(d.byType)) {
			if len(types) > 0 && !slices.ContainsFunc(types, func(kind resource.Type) bool { return kind.Name == name }) {
				continue
			}
			for _, key := range d.byType[name] {
				if !yield(d.records[key]) {
					return
				}
			}
		}
	}
}

// RecordLabel names a record with a short label: a person's name, an event's type and date, or a note's first line.
type RecordLabel struct {
	resource.RecordRef
	Label string `json:"label"`
}

func auditRecord(kind resource.Type, record resource.Object) RecordLabel {
	label := record.Str("title")
	switch kind {
	case resource.People:
		label = resource.PersonSummary(record).Str("name")
	case resource.Media:
		label = record.Str("desc")
	case resource.Events:
		label = record.Str("type") + " " + dates.DateText(record.Obj("date"))
	case resource.Notes:
		label, _, _ = strings.Cut(strings.TrimSpace(record.Obj("text").Str("string")), "\n")
		label = resource.Shorten(label, 100)
	case resource.Citations:
		label = resource.Shorten(record.Str("page"), 100)
	}
	return RecordLabel{RecordRef: resource.RefOf(kind, record), Label: strings.TrimSpace(label)}
}

// annotateTasks marks note findings whose note describes a native task, so a
// reviewer does not treat a task description as a loose profile note. Whole-tree
// audits already hold every owner and tag; scoped audits read backlinks only for
// the returned note findings.
func (d *auditData) annotateTasks(ctx context.Context, lookup *resource.Lookup, all bool, findings []AuditFinding) error {
	notes, seen := []string{}, map[string]bool{}
	for _, finding := range findings {
		for _, ref := range finding.Records {
			if handle := ref.Handle; ref.Type == resource.Notes.Singular && !seen[handle] && resource.IsTaskDescriptionNote(d.get(resource.Notes, handle)) {
				seen[handle] = true
				notes = append(notes, handle)
			}
		}
	}
	if len(notes) == 0 {
		return nil
	}
	taskTag := ""
	if all {
		for _, snapshot := range d.records {
			if snapshot.Type == resource.Tags && snapshot.Record.Str("name") == resource.TaskTag {
				taskTag = snapshot.Record.Str("handle")
			}
		}
	} else {
		tag, err := lookup.TagByName(ctx, resource.TaskTag)
		if err != nil {
			return err
		}
		taskTag = tag.Str("handle")
	}
	if taskTag == "" {
		return nil
	}
	tasks := map[string][]resource.Object{}
	for _, handle := range notes {
		owners := d.owners[auditKey(resource.Notes, handle)]
		if !all {
			incoming, err := lookup.Incoming(ctx, resource.Notes, handle)
			if err != nil {
				return err
			}
			owners = incoming
			sources := []resource.Reference{}
			for _, owner := range owners {
				if owner.Type == resource.Sources {
					sources = append(sources, owner)
				}
			}
			if err := lookup.BatchReferences(ctx, sources); err != nil {
				return err
			}
		}
		for _, owner := range owners {
			if owner.Type != resource.Sources {
				continue
			}
			source := d.get(resource.Sources, owner.Handle)
			if source == nil {
				record, err := lookup.ByHandle(ctx, owner.Type, owner.Handle)
				if err != nil {
					return err
				}
				source = record
			}
			if slices.Contains(resource.HandleValues(source, "tag_list"), taskTag) && slices.Contains(resource.HandleValues(source, "note_list"), handle) {
				summary := resource.TaskSummary(source)
				tasks[handle] = append(tasks[handle], resource.Object{"gramps_id": summary["gramps_id"], "handle": summary["handle"], "title": summary["title"], "status": summary["status"]})
			}
		}
	}
	for _, finding := range findings {
		described := []resource.Object{}
		for _, ref := range finding.Records {
			if ref.Type == resource.Notes.Singular {
				described = append(described, tasks[ref.Handle]...)
			}
		}
		if len(described) > 0 {
			finding.Details["task_description_for"] = described
		}
	}
	return nil
}
