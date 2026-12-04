package merge

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/audit"
	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/write"
)

// DuplicateSelection is one requested group of resolved handles. Survivor is
// an explicit override, or empty for the deterministic choice.
type DuplicateSelection struct {
	Members  []string `json:"members"`
	Survivor string   `json:"survivor,omitempty"`
}

// DuplicateNoteMerge merges notes whose complete content is identical once
// their owners share one survivor. Only tags and privacy may differ, which
// native note merges combine without discarding anything.
type DuplicateNoteMerge struct {
	Survivor resource.Object   `json:"survivor"`
	Others   []resource.Object `json:"others"`
}

// DuplicateGroup is one group's reviewed merges. RecordChanges counts the
// records they change.
type DuplicateGroup struct {
	Key           string                `json:"key"`
	Survivor      resource.Object       `json:"survivor"`
	Others        []resource.Object     `json:"others"`
	Merges        []planmodel.MergePlan `json:"merges"`
	Notes         []DuplicateNoteMerge  `json:"notes"`
	Blockers      []string              `json:"blockers"`
	RecordChanges int                   `json:"record_changes"`
}

// DuplicatePlan binds a reviewed selection of equivalent citation, source,
// media or note groups to one server and tree. Blocked groups stay in Skipped when requested, so the
// review hash still covers the decision to leave them alone.
type DuplicatePlan struct {
	Type        resource.Type        `json:"type"`
	Server      string               `json:"server"`
	Tree        string               `json:"tree"`
	Selection   []DuplicateSelection `json:"selection"`
	SkipBlocked bool                 `json:"skip_blocked"`
	Groups      []DuplicateGroup     `json:"groups"`
	Skipped     []DuplicateGroup     `json:"skipped"`
}

// DuplicateStep is one pairwise native merge in execution order.
type DuplicateStep struct {
	Group      int           `json:"group"`
	Type       resource.Type `json:"type"`
	Survivor   string        `json:"survivor"`
	SurvivorID string        `json:"survivor_id"`
	Other      string        `json:"other"`
	OtherID    string        `json:"other_id"`
	merge      int
	note       int
}

type DuplicateOptions struct {
	Kind        resource.Type
	Groups      [][]string
	Labels      map[string]string // audited Gramps IDs for handle references, used only to name stale members
	Survivors   []string
	Accepted    []string
	SkipBlocked bool
	Expect      string
	DryRun      bool
}

// prepareDuplicateMerges resolves the requested groups and survivors, then
// reads them through the shared request cache.
func prepareDuplicateMerges(ctx context.Context, client *gramps.Client, lookup *resource.Lookup, kind resource.Type, groups [][]string, labels map[string]string, survivors []string, skipBlocked bool) (DuplicatePlan, error) {
	rule, ok := audit.DuplicateRule(kind)
	if !ok {
		return DuplicatePlan{}, fault.InvalidInput(fmt.Errorf("%s have no audit duplicate rule for batch merges", kind.Name))
	}
	if len(groups) == 0 {
		return DuplicatePlan{}, fault.InvalidInput(errors.New("select at least one duplicate group"))
	}
	refs := slices.Concat(append(slices.Clone(groups), survivors)...)
	if err := lookup.Resolve(ctx, kind, refs); err != nil {
		return DuplicatePlan{}, staleDuplicateGroups(ctx, lookup, kind, rule, groups, labels, err)
	}
	handle := func(ref string) (string, error) {
		record, err := lookup.Find(ctx, kind, ref)
		return record.Str("handle"), err
	}
	selection := make([]DuplicateSelection, len(groups))
	owner := map[string]int{}
	for i, group := range groups {
		if len(group) < 2 {
			return DuplicatePlan{}, fault.InvalidInput(fmt.Errorf("duplicate group %d needs at least two %s", i+1, kind.Name))
		}
		for _, ref := range group {
			member, err := handle(ref)
			if err != nil {
				return DuplicatePlan{}, err
			}
			if _, seen := owner[member]; seen {
				return DuplicatePlan{}, fault.InvalidInput(fmt.Errorf("%s %s is selected more than once", kind.Singular, ref))
			}
			owner[member] = i
			selection[i].Members = append(selection[i].Members, member)
		}
	}
	for _, ref := range survivors {
		survivor, err := handle(ref)
		if err != nil {
			return DuplicatePlan{}, err
		}
		group, ok := owner[survivor]
		if !ok {
			return DuplicatePlan{}, fault.InvalidInput(fmt.Errorf("--survivor %s is not in a selected group", ref))
		}
		if selection[group].Survivor != "" {
			return DuplicatePlan{}, fault.InvalidInput(fmt.Errorf("duplicate group %d has more than one --survivor", group+1))
		}
		selection[group].Survivor = survivor
	}
	return prepareDuplicateSelection(ctx, client, lookup, kind, rule, selection, skipBlocked)
}

func prepareDuplicateSelection(ctx context.Context, client *gramps.Client, lookup *resource.Lookup, kind resource.Type, rule audit.RuleID, selection []DuplicateSelection, skipBlocked bool) (DuplicatePlan, error) {
	plan := DuplicatePlan{Type: kind, Selection: selection, SkipBlocked: skipBlocked, Groups: []DuplicateGroup{}, Skipped: []DuplicateGroup{}}
	var err error
	if plan.Server, plan.Tree, err = endpoint.Binding(ctx, client); err != nil {
		return plan, err
	}
	all := []string{}
	for _, group := range selection {
		all = append(all, group.Members...)
	}
	if err := lookup.Batch(ctx, kind, all); err != nil {
		groups := [][]string{}
		for _, group := range selection {
			refs := []string{}
			for _, handle := range group.Members {
				refs = append(refs, "handle:"+handle)
			}
			groups = append(groups, refs)
		}
		return plan, staleDuplicateGroups(ctx, lookup, kind, rule, groups, nil, err)
	}
	records := make([]resource.Object, len(all))
	for i, handle := range all {
		if records[i], err = lookup.ByHandle(ctx, kind, handle); err != nil {
			return plan, err
		}
	}
	keys, err := audit.DuplicateKeys(ctx, lookup, kind, records)
	if err != nil {
		return plan, err
	}
	offset := 0
	for _, selected := range selection {
		members, memberKeys := records[offset:offset+len(selected.Members)], keys[offset:offset+len(selected.Members)]
		offset += len(selected.Members)
		group, err := prepareDuplicateGroup(ctx, client, lookup, plan.Server, plan.Tree, kind, rule, members, memberKeys, selected.Survivor)
		if err != nil {
			return plan, err
		}
		if skipBlocked && len(group.blockers()) > 0 {
			plan.Skipped = append(plan.Skipped, group)
		} else {
			plan.Groups = append(plan.Groups, group)
		}
	}
	return plan, nil
}

// staleDuplicateGroups explains a failed read of the selected members by naming
// each group with a member that no longer exists, usually because an earlier
// run already merged it, by its labeled Gramps ID when known. Any other read
// failure is returned unchanged.
func staleDuplicateGroups(ctx context.Context, lookup *resource.Lookup, kind resource.Type, rule audit.RuleID, groups [][]string, labels map[string]string, readErr error) error {
	stale := []string{}
	for i, group := range groups {
		missing, remaining := []string{}, []string{}
		for _, ref := range group {
			record, err := lookup.Find(ctx, kind, ref)
			switch {
			case err == nil:
				remaining = append(remaining, record.Str("gramps_id"))
			case resource.IsNotFound(err):
				if label := labels[ref]; label != "" {
					missing = append(missing, label)
				} else {
					missing = append(missing, strings.Replace(ref, "handle:", "handle ", 1))
				}
			default:
				return readErr
			}
		}
		if len(missing) > 0 {
			if len(remaining) == 0 {
				remaining = append(remaining, "none")
			}
			stale = append(stale, fmt.Sprintf("group %d has no %s %s (remaining: %s)", i+1, kind.Singular, strings.Join(missing, ", "), strings.Join(remaining, ", ")))
		}
	}
	if len(stale) == 0 {
		return readErr
	}
	return fault.InvalidInput(fmt.Errorf("%d selected duplicate group(s) are stale: %s; a missing %s was usually merged or deleted after the audit, so rerun audit run --rule %s and select from the fresh findings", len(stale), strings.Join(stale, "; "), kind.Singular, rule))
}

// duplicateOrder prefers the lowest Gramps ID: shorter IDs first, then
// lexical order, then handle. This keeps the oldest numbered record.
func duplicateOrder(a, b resource.Object) int {
	first, second := a.Str("gramps_id"), b.Str("gramps_id")
	if len(first) != len(second) {
		return len(first) - len(second)
	}
	if c := strings.Compare(first, second); c != 0 {
		return c
	}
	return strings.Compare(a.Str("handle"), b.Str("handle"))
}

// prepareDuplicateGroup previews every pair through the planning lookup, so
// pairs share the reads of the survivor and of records referencing several
// members.
func prepareDuplicateGroup(ctx context.Context, client *gramps.Client, lookup *resource.Lookup, server, tree string, kind resource.Type, rule audit.RuleID, members []resource.Object, keys []string, survivor string) (DuplicateGroup, error) {
	group := DuplicateGroup{Key: keys[0], Merges: []planmodel.MergePlan{}, Notes: []DuplicateNoteMerge{}, Blockers: []string{}}
	for i, member := range members {
		if keys[i] == "" {
			group.Blockers = append(group.Blockers, kind.Singular+" "+member.Str("gramps_id")+" has no identity compared by "+string(rule))
		} else if keys[i] != keys[0] {
			group.Blockers = append(group.Blockers, kind.Singular+" "+member.Str("gramps_id")+" no longer has metadata equivalent to "+members[0].Str("gramps_id"))
		}
	}
	ordered := slices.Clone(members)
	slices.SortStableFunc(ordered, duplicateOrder)
	index := 0
	if survivor != "" {
		index = slices.IndexFunc(ordered, func(record resource.Object) bool { return record.Str("handle") == survivor })
	}
	group.Survivor = ordered[index]
	group.Others = slices.Delete(ordered, index, index+1)
	if len(group.Blockers) > 0 {
		return group, nil
	}
	for _, other := range group.Others {
		merge, err := PrepareWith(ctx, client, lookup, server, tree, kind, "handle:"+group.Survivor.Str("handle"), "handle:"+other.Str("handle"))
		if err != nil {
			return group, err
		}
		group.Merges = append(group.Merges, merge)
		group.RecordChanges += merge.RecordChanges()
	}
	if kind == resource.Notes {
		return group, nil
	}
	notes, changes, err := duplicateNoteMerges(ctx, lookup, kind, append([]resource.Object{group.Survivor}, group.Others...))
	group.Notes = notes
	group.RecordChanges += changes
	return group, err
}

// duplicateNoteMerges groups the notes that will share the surviving record
// by their complete content, apart from merged tags and privacy, and bounds
// the records their merges change.
func duplicateNoteMerges(ctx context.Context, lookup *resource.Lookup, kind resource.Type, owners []resource.Object) ([]DuplicateNoteMerge, int, error) {
	handles := []string{}
	for _, owner := range owners {
		for _, handle := range resource.HandleValues(owner, "note_list") {
			if !slices.Contains(handles, handle) {
				handles = append(handles, handle)
			}
		}
	}
	if err := lookup.Batch(ctx, resource.Notes, handles); err != nil {
		return nil, 0, err
	}
	survivorNotes := resource.HandleValues(owners[0], "note_list")
	byKey := map[string][]resource.Object{}
	order := []string{}
	for _, handle := range handles {
		note, err := lookup.ByHandle(ctx, resource.Notes, handle)
		if err != nil {
			return nil, 0, err
		}
		key, err := duplicateNoteKey(note)
		if err != nil {
			return nil, 0, err
		}
		if byKey[key] == nil {
			order = append(order, key)
		}
		byKey[key] = append(byKey[key], note)
	}
	merges, changes := []DuplicateNoteMerge{}, 0
	for _, key := range order {
		notes := byKey[key]
		if len(notes) < 2 {
			continue
		}
		// A note already on the surviving record keeps its place; otherwise
		// the lowest Gramps ID survives.
		slices.SortStableFunc(notes, func(a, b resource.Object) int {
			first, second := slices.Index(survivorNotes, a.Str("handle")), slices.Index(survivorNotes, b.Str("handle"))
			if (first >= 0) != (second >= 0) {
				if first >= 0 {
					return -1
				}
				return 1
			}
			if first >= 0 {
				return first - second
			}
			return duplicateOrder(a, b)
		})
		count, err := noteMergeRecordChanges(ctx, lookup, kind, owners, notes)
		if err != nil {
			return nil, 0, err
		}
		merges, changes = append(merges, DuplicateNoteMerge{Survivor: notes[0], Others: notes[1:]}), changes+count
	}
	return merges, changes, nil
}

// noteMergeRecordChanges counts the records merging notes[1:] in turn into
// notes[0] commits once the owners share one survivor: each merge's two notes
// and the records then referencing the removed note, a merged owner counting
// as the surviving owner.
func noteMergeRecordChanges(ctx context.Context, lookup *resource.Lookup, kind resource.Type, owners, notes []resource.Object) (int, error) {
	survivor, merged := resource.Reference{Type: kind, Handle: owners[0].Str("handle")}, []resource.Reference{}
	for _, owner := range owners[1:] {
		merged = append(merged, resource.Reference{Type: kind, Handle: owner.Str("handle")})
	}
	resolve := func(ref resource.Reference) resource.Reference {
		if slices.Contains(merged, ref) {
			return survivor
		}
		return ref
	}
	changes := 0
	for _, note := range notes[1:] {
		refs, err := lookup.Incoming(ctx, resource.Notes, note.Str("handle"))
		if err != nil {
			return 0, err
		}
		merge := planmodel.MergePlan{Type: resource.Notes, Survivor: notes[0], Other: note}
		changes += planmodel.MergeRecordChanges(len(Committed(merge, refs, resolve)))
	}
	return changes, nil
}

func duplicateNoteKey(note resource.Object) (string, error) {
	content, err := resource.Clone(note)
	if err != nil {
		return "", err
	}
	for _, field := range slices.Concat(schema.ServerManaged, []string{"_class", "tag_list", "private"}) {
		delete(content, field)
	}
	return planmodel.Hash(content)
}

func (group DuplicateGroup) blockers() []string {
	blockers := slices.Clone(group.Blockers)
	for _, merge := range group.Merges {
		for _, blocker := range merge.Blockers {
			blockers = append(blockers, merge.Other.Str("gramps_id")+": "+blocker)
		}
	}
	return blockers
}

func (plan DuplicatePlan) ReviewHash() (string, error) { return planmodel.Hash(plan) }

// Discarded lists every nonempty field a native merge in the plan would drop.
func (plan DuplicatePlan) Discarded() []string {
	fields := []string{}
	for _, group := range plan.Groups {
		for _, merge := range group.Merges {
			fields = append(fields, merge.Discarded...)
		}
	}
	slices.Sort(fields)
	return slices.Compact(fields)
}

func (plan DuplicatePlan) Validate(accepted []string) error {
	if len(plan.Groups) == 0 {
		return fault.InvalidInput(errors.New("no unblocked duplicate groups remain in this selection"))
	}
	for i, group := range plan.Groups {
		if blockers := group.blockers(); len(blockers) > 0 {
			return fault.InvalidInput(fmt.Errorf("duplicate group %d (%s) is blocked: %s; remove it or use --skip-blocked", i+1, group.Survivor.Str("gramps_id"), strings.Join(blockers, "; ")))
		}
	}
	discarded := plan.Discarded()
	for _, field := range accepted {
		if !slices.Contains(discarded, field) {
			return fault.InvalidInput(fmt.Errorf("--accept-discard %s is not a discarded field in this review", field))
		}
	}
	for _, field := range discarded {
		if !slices.Contains(accepted, field) {
			return fault.InvalidInput(fmt.Errorf("a merge would discard nonempty field %s; preserve it first or explicitly supply --accept-discard %s", plan.Type.Kind().FieldLabel(field), field))
		}
	}
	return nil
}

// Steps lists the group's merges, then the note merges they make possible, for
// each group in selection order.
func (plan DuplicatePlan) Steps() []DuplicateStep {
	steps := []DuplicateStep{}
	for g, group := range plan.Groups {
		for m, merge := range group.Merges {
			steps = append(steps, DuplicateStep{Group: g, Type: plan.Type, Survivor: merge.Survivor.Str("handle"), SurvivorID: merge.Survivor.Str("gramps_id"), Other: merge.Other.Str("handle"), OtherID: merge.Other.Str("gramps_id"), merge: m, note: -1})
		}
		for n, notes := range group.Notes {
			for _, other := range notes.Others {
				steps = append(steps, DuplicateStep{Group: g, Type: resource.Notes, Survivor: notes.Survivor.Str("handle"), SurvivorID: notes.Survivor.Str("gramps_id"), Other: other.Str("handle"), OtherID: other.Str("gramps_id"), merge: -1, note: n})
			}
		}
	}
	return steps
}

func (plan DuplicatePlan) StepLabels() []write.StepLabel {
	labels := []write.StepLabel{}
	for _, step := range plan.Steps() {
		into := resource.RecordRef{Type: step.Type.Singular, Handle: step.Survivor, GrampsID: step.SurvivorID}
		labels = append(labels, write.StepLabel{Action: "merge", RecordRef: resource.RecordRef{Type: step.Type.Singular, Handle: step.Other, GrampsID: step.OtherID}, Into: &into})
	}
	return labels
}

type duplicateReview struct {
	DuplicatePlan
	accepted []string
}

// DuplicateMember names a group member by handle and Gramps ID.
type DuplicateMember struct {
	Handle   string `json:"handle"`
	GrampsID string `json:"gramps_id"`
}

func duplicateMember(record resource.Object) DuplicateMember {
	return DuplicateMember{Handle: record.Str("handle"), GrampsID: record.Str("gramps_id")}
}

// DuplicateSurvivor is a group's survivor and the stored fields, null when absent, that identify a record of its type: a citation's page, a source's title, a media record's description and MIME type, a note's type and text.
type DuplicateSurvivor struct {
	DuplicateMember
	Fields resource.Object `json:",embed"`
	title  string
}

// duplicateSummaryFields identify a survivor in previews.
var duplicateSummaryFields = map[resource.Type][]string{resource.Citations: {"page"}, resource.Sources: {"title"}, resource.Media: {"desc", "mime"}, resource.Notes: {"type", "text"}}

func duplicateSurvivor(kind resource.Type, record resource.Object) DuplicateSurvivor {
	fields := resource.Object{}
	for _, field := range duplicateSummaryFields[kind] {
		fields[field] = record[field]
	}
	return DuplicateSurvivor{duplicateMember(record), fields, kind.Title(record)}
}

// DuplicateGroupPreview is one group's review: its survivor and the records merged into it, by Gramps ID and handle, the records whose references move, the note merges that follow, the fields lost and what blocks the group.
type DuplicateGroupPreview struct {
	Survivor        DuplicateSurvivor      `json:"survivor"`
	Others          []DuplicateMember      `json:"others"`
	Incoming        []MergeRecord          `json:"incoming"`
	Notes           []DuplicateNotePreview `json:"notes"`
	DiscardedFields []string               `json:"discarded_fields"`
	Blockers        []string               `json:"blockers"`
}

// DuplicateNotePreview is a note merge a group makes possible: the surviving note's Gramps ID, the notes merged into it, and its type and shortened text.
type DuplicateNotePreview struct {
	Survivor string   `json:"survivor"`
	Others   []string `json:"others"`
	Type     any      `json:"type"`
	Text     string   `json:"text"`
}

func (group DuplicateGroup) preview(kind resource.Type) DuplicateGroupPreview {
	preview := DuplicateGroupPreview{Survivor: duplicateSurvivor(kind, group.Survivor), Others: []DuplicateMember{}, Incoming: []MergeRecord{}, Notes: []DuplicateNotePreview{}, DiscardedFields: []string{}, Blockers: group.blockers()}
	members := map[string]bool{group.Survivor.Str("handle"): true}
	for _, other := range group.Others {
		preview.Others = append(preview.Others, duplicateMember(other))
		members[other.Str("handle")] = true
	}
	for _, merge := range group.Merges {
		preview.DiscardedFields = append(preview.DiscardedFields, merge.Discarded...)
		for _, entry := range mergeRecords(merge) {
			if entry.Type == kind.Singular && members[entry.Handle] {
				continue
			}
			if i := slices.IndexFunc(preview.Incoming, func(seen MergeRecord) bool { return seen.RecordRef == entry.RecordRef }); i >= 0 {
				preview.Incoming[i].Paths = append(preview.Incoming[i].Paths, entry.Paths...)
			} else {
				preview.Incoming = append(preview.Incoming, entry)
			}
		}
	}
	slices.Sort(preview.DiscardedFields)
	preview.DiscardedFields = slices.Compact(preview.DiscardedFields)
	for _, merge := range group.Notes {
		ids := []string{}
		for _, other := range merge.Others {
			ids = append(ids, other.Str("gramps_id"))
		}
		preview.Notes = append(preview.Notes, DuplicateNotePreview{Survivor: merge.Survivor.Str("gramps_id"), Others: ids, Type: merge.Survivor["type"], Text: resource.Shorten(merge.Survivor.Obj("text").Str("string"), 160)})
	}
	return preview
}

// DuplicatePreview reviews a duplicate merge batch: its groups, those skipped as blocked, how many records of each type the merges remove, every field they discard, and the records they change.
type DuplicatePreview struct {
	write.PreviewHead
	Action          string                  `json:"action"`
	Type            string                  `json:"type"`
	Groups          []DuplicateGroupPreview `json:"groups"`
	Count           int                     `json:"count"`
	Skipped         []DuplicateGroupPreview `json:"skipped"`
	Removed         map[string]int          `json:"removed"`
	DiscardedFields []string                `json:"discarded_fields"`
	RecordChanges   int                     `json:"record_changes"`
	CanApply        bool                    `json:"can_apply"`
}

func (v DuplicatePreview) RenderText(p *output.Layout) {
	p.Line("Merge duplicate", v.Type, "records")
	p.Fields(output.Field("Record changes", v.RecordChanges), output.Field("Can apply", v.CanApply))
	survivor := resource.RecordRef{Type: v.Type}
	renderDuplicateGroups(p, "Groups", survivor, v.Groups)
	if len(v.Skipped) > 0 {
		renderDuplicateGroups(p, "Skipped groups", survivor, v.Skipped)
	}
	renderMergeDetails(p, survivor.FieldLabels(v.DiscardedFields...), nil, nil)
	v.PreviewHead.RenderText(p)
}

func renderDuplicateGroups(p *output.Layout, label string, survivor resource.RecordRef, groups []DuplicateGroupPreview) {
	p.Section(label, len(groups), func(p *output.Layout) {
		for _, group := range groups {
			p.Line("Survivor:", group.Survivor.GrampsID, group.Survivor.title)
			p.Indent(func(p *output.Layout) {
				for _, other := range group.Others {
					p.Line("Merge:", other.GrampsID)
				}
				for _, incoming := range group.Incoming {
					p.Line("Incoming:", incoming.TextLabel(), incoming.FieldLabels(incoming.Paths...))
				}
				for _, note := range group.Notes {
					p.Line("Merge notes:", strings.Join(note.Others, ", "), "→", note.Survivor, note.Text)
				}
				renderMergeDetails(p, survivor.FieldLabels(group.DiscardedFields...), group.Blockers, nil)
			})
		}
	})
}

func (review duplicateReview) Preview(hash string) output.Text {
	return review.preview(hash)
}

func (review duplicateReview) preview(hash string) DuplicatePreview {
	plan := review.DuplicatePlan
	preview := DuplicatePreview{PreviewHead: write.PreviewHead{DryRun: true, ReviewHash: hash}, Action: "merge_duplicates", Type: plan.Type.Singular, Groups: []DuplicateGroupPreview{}, Skipped: []DuplicateGroupPreview{}, Removed: map[string]int{}, DiscardedFields: plan.Discarded(), RecordChanges: plan.recordChanges(), CanApply: plan.Validate(review.accepted) == nil}
	for _, group := range plan.Groups {
		preview.Groups = append(preview.Groups, group.preview(plan.Type))
	}
	for _, step := range plan.Steps() {
		preview.Removed[step.Type.Name]++
	}
	for _, group := range plan.Skipped {
		preview.Skipped = append(preview.Skipped, group.preview(plan.Type))
	}
	preview.Count = len(preview.Groups)
	return preview
}

// recordChanges bounds the records the merges of every unskipped group change.
func (plan DuplicatePlan) recordChanges() int {
	changes := 0
	for _, group := range plan.Groups {
		changes += group.RecordChanges
	}
	return changes
}

func Duplicates(ctx context.Context, runtime write.Runtime, options DuplicateOptions) (write.Result, error) {
	return write.Reviewed[duplicateReview]{
		Prepare: func(ctx context.Context, client *gramps.Client) (duplicateReview, error) {
			plan, err := prepareDuplicateMerges(ctx, client, resource.NewLookup(client), options.Kind, options.Groups, options.Labels, options.Survivors, options.SkipBlocked)
			return duplicateReview{plan, options.Accepted}, err
		},
		Stale:    "duplicate groups, backlinks or notes changed since review; no merge sent",
		Dispatch: mergeDuplicates,
	}.Run(ctx, runtime, write.Review{Expect: options.Expect, DryRun: options.DryRun, Required: true})
}

func mergeDuplicates(ctx context.Context, session *write.Session, review duplicateReview) (write.Result, error) {
	plan := review.DuplicatePlan
	if err := plan.Validate(review.accepted); err != nil {
		return write.Result{}, err
	}
	change, err := session.Declare(plan.recordChanges())
	if err != nil {
		return write.Result{}, err
	}
	steps := plan.Steps()
	return session.RunBatch(ctx, change, plan.StepLabels(), func(i int) (write.Result, error) {
		// The plan was prepared under the lock, every pair included; until the
		// first merge is sent, the first pair's merge is still current.
		var prepared *planmodel.MergePlan
		if i == 0 && steps[i].merge >= 0 {
			prepared = &plan.Groups[steps[i].Group].Merges[steps[i].merge]
		}
		return mergeDuplicateStep(ctx, session, change, plan, steps[i], prepared)
	})
}

// mergeDuplicateStep prepares one pairwise merge again from current records
// with the plan's binding, unless prepared is a plan made under the lock since
// the last write, and sends it without preparing it again. It may only discard
// fields reviewed for that pair, and note merges must find the reviewed
// content with both notes now owned by the surviving record.
func mergeDuplicateStep(ctx context.Context, session *write.Session, change write.Change, plan DuplicatePlan, step DuplicateStep, prepared *planmodel.MergePlan) (write.Result, error) {
	kind, client := step.Type, session.Client()
	var current planmodel.MergePlan
	if prepared != nil {
		current = *prepared
	} else {
		var err error
		current, err = PrepareWith(ctx, client, resource.NewLookup(client), plan.Server, plan.Tree, kind, "handle:"+step.Survivor, "handle:"+step.Other)
		if err != nil {
			return write.Result{}, err
		}
	}
	if len(current.Blockers) > 0 {
		return write.Result{}, fmt.Errorf("%s merge of %s into %s is now blocked: %v", kind.Singular, step.OtherID, step.SurvivorID, current.Blockers)
	}
	group := plan.Groups[step.Group]
	if step.merge >= 0 {
		for _, field := range current.Discarded {
			if !slices.Contains(group.Merges[step.merge].Discarded, field) {
				return write.Result{}, fmt.Errorf("merging %s into %s would now discard unreviewed field %s", step.OtherID, step.SurvivorID, kind.Kind().FieldLabel(field))
			}
		}
	} else {
		reviewed := group.Notes[step.note]
		want, err := duplicateNoteKey(reviewed.Survivor)
		if err != nil {
			return write.Result{}, err
		}
		for _, note := range []resource.Object{current.Survivor, current.Other} {
			if got, err := duplicateNoteKey(note); err != nil || got != want {
				return write.Result{}, errors.Join(err, fmt.Errorf("note %s changed since review", note.Str("gramps_id")))
			}
		}
		// The surviving owner references the removed note, so the merge
		// commits it.
		owner := slices.IndexFunc(current.Incoming, func(entry planmodel.MergeIncoming) bool {
			return entry.Type == plan.Type && entry.Record.Str("handle") == group.Survivor.Str("handle")
		})
		for _, handle := range []string{step.Survivor, step.Other} {
			if owner < 0 || !slices.Contains(resource.HandleValues(current.Incoming[owner].Record, "note_list"), handle) {
				return write.Result{}, fmt.Errorf("note %s is not owned by surviving %s %s", handle, plan.Type.Singular, group.Survivor.Str("gramps_id"))
			}
		}
		if len(current.Discarded) > 0 {
			return write.Result{}, fmt.Errorf("merging note %s into %s would discard %v", step.OtherID, step.SurvivorID, current.Discarded)
		}
	}
	hash, err := current.ReviewHash()
	if err != nil {
		return write.Result{}, err
	}
	return sendReviewed(ctx, session, change, current, hash)
}
