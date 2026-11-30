package merge

import (
	"context"
	"fmt"
	"io"
	"maps"
	"slices"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
)

// mergeVerification reports a dispatched merge. Once the removal is confirmed,
// an uncertain outcome keeps the survivor and removed-record receipts.
type mergeVerification struct {
	plan   planmodel.MergePlan
	hash   string
	merged resource.Object
}

// removal returns the verified survivor and removed-record receipts.
func (v *mergeVerification) removal() []planmodel.Record {
	kind := v.plan.Type
	return []planmodel.Record{write.Receipt(write.Step{Type: kind, Before: v.plan.Survivor, After: v.merged}, v.merged, true), {Type: kind.Singular, Handle: v.plan.Other.Str("handle"), GrampsID: v.plan.Other.Str("gramps_id"), Outcome: planmodel.Deleted, Verified: true}}
}

func (v *mergeVerification) uncertain() planmodel.Outcome {
	plan, kind := v.plan, v.plan.Type
	survivor, other := plan.Survivor.Str("handle"), plan.Other.Str("handle")
	recovery := []string{
		"Inspect " + kind.Name + " get " + survivor + ", " + kind.Name + " get " + other + " and the reviewed incoming records",
		"Use history list to inspect related transactions",
	}
	result := planmodel.Outcome{Outcome: planmodel.Uncertain, Verified: false, Affected: []planmodel.Record{{Type: kind.Singular, Handle: survivor, GrampsID: plan.Survivor.Str("gramps_id"), Outcome: planmodel.Uncertain}, {Type: kind.Singular, Handle: other, GrampsID: plan.Other.Str("gramps_id"), Outcome: planmodel.Uncertain}}, Recovery: recovery}
	if v.merged != nil {
		copy(result.Affected, v.removal())
	}
	for _, entry := range v.plan.Incoming {
		result.Affected = append(result.Affected, planmodel.Record{Type: entry.Type.Singular, Handle: entry.Record.Str("handle"), GrampsID: entry.Record.Str("gramps_id"), Outcome: planmodel.Uncertain})
	}
	return result
}

// MergeFailure is an unverified merge's failure details: the candidates by handle, the reviewed plan's hash and the vital selections it reviewed.
type MergeFailure struct {
	SurvivorHandle  string                 `json:"survivor_handle"`
	RemovedHandle   string                 `json:"removed_handle"`
	ReviewHash      string                 `json:"review_hash"`
	VitalSelections []planmodel.MergeVital `json:"vital_selections"`
}

func (r MergeFailure) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Fields(output.Field("Review hash", r.ReviewHash))
	renderMergeDetails(p, nil, nil, r.VitalSelections)
	return p.Err()
}

func (v *mergeVerification) fail(err error) (write.Result, error) {
	outcome := v.uncertain()
	return write.Result{Outcome: outcome}, &write.OutcomeError{Result: outcome, Details: MergeFailure{SurvivorHandle: v.plan.Survivor.Str("handle"), RemovedHandle: v.plan.Other.Str("handle"), ReviewHash: v.hash, VitalSelections: v.plan.Vitals}, Err: err}
}

// verify reads a dispatched merge back, because the native merge endpoints
// return no stored state: the removed record is gone and neither the survivor
// nor any reviewed incoming record still references it. Gramps core owns the
// merged content; the diff and receipts compare the readback with the review.
func (v *mergeVerification) verify(ctx context.Context, client *gramps.Client) (write.Result, error) {
	plan, kind := v.plan, v.plan.Type
	survivor, other := plan.Survivor.Str("handle"), plan.Other.Str("handle")
	merged, err := resource.Stored(ctx, client, kind, survivor)
	if err != nil {
		return v.fail(fmt.Errorf("merge survivor readback failed: %w", err))
	}
	if _, err := resource.Stored(ctx, client, kind, other); !resource.IsNotFound(err) {
		if err == nil {
			err = fmt.Errorf("removed record still exists")
		}
		return v.fail(fmt.Errorf("merge disappearance could not be verified: %w", err))
	}
	v.merged = merged
	if len(resource.ReferenceLocations(merged, kind, other)) != 0 {
		return v.fail(fmt.Errorf("survivor retains a reference to the removed record"))
	}
	changes, changed, err := v.verifyRedirected(ctx, resource.NewLookup(client))
	if err != nil {
		return v.fail(err)
	}
	diff := append([]planmodel.RecordDiff{write.Diff(kind, plan.Survivor, merged), write.Diff(kind, plan.Other, nil)}, changes...)
	outcome := planmodel.Outcome{Outcome: planmodel.Merged, Verified: true, Affected: append(v.removal(), changed...)}
	return write.Result{Value: MergeResult{RecordRef: resource.RecordRef{Type: kind.Singular, Handle: survivor, GrampsID: merged.Str("gramps_id")}, Name: mergeName(kind, merged), RemovedHandle: other, ReviewHash: v.hash, DiscardedFields: plan.Discarded, VitalSelections: plan.Vitals}, Record: merged, Outcome: outcome, Diff: diff}, nil
}

// MergeResult reports a verified merge: the survivor, the removed record's handle, the reviewed plan's hash, and the fields and vital selections the merge discarded or kept.
type MergeResult struct {
	resource.RecordRef
	Name            string                 `json:"-"`
	RemovedHandle   string                 `json:"removed_handle"`
	ReviewHash      string                 `json:"review_hash"`
	DiscardedFields []string               `json:"discarded_fields"`
	VitalSelections []planmodel.MergeVital `json:"vital_selections"`
}

func (r MergeResult) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line("Survivor:", r.TextLabel(), r.Name)
	renderMergeDetails(p, r.DiscardedFields, nil, r.VitalSelections)
	return p.Err()
}

// verifyRedirected reads every other record the merge committed and confirms
// none still references the removed record, returning the changed records.
func (v *mergeVerification) verifyRedirected(ctx context.Context, lookup *resource.Lookup) ([]planmodel.RecordDiff, []planmodel.Record, error) {
	kind, other := v.plan.Type, v.plan.Other.Str("handle")
	entries := v.plan.Incoming
	byType := map[resource.Type][]string{}
	for _, entry := range entries {
		byType[entry.Type] = append(byType[entry.Type], entry.Record.Str("handle"))
	}
	for _, t := range slices.SortedFunc(maps.Keys(byType), resource.Type.Compare) {
		if err := lookup.Batch(ctx, t, byType[t]); err != nil {
			return nil, nil, err
		}
	}
	diff, changed := []planmodel.RecordDiff{}, []planmodel.Record{}
	for _, entry := range entries {
		t, handle := entry.Type, entry.Record.Str("handle")
		current, err := lookup.ByHandle(ctx, t, handle)
		if err != nil {
			return nil, nil, err
		}
		if len(resource.ReferenceLocations(current, kind, other)) != 0 {
			return nil, nil, fmt.Errorf("%s %s still references the removed record", t.Singular, handle)
		}
		if len(resource.Changes(entry.Record, current)) > 0 {
			diff = append(diff, write.Diff(t, entry.Record, current))
			changed = append(changed, write.Receipt(write.Step{Type: t, Before: entry.Record, After: current}, current, true))
		}
	}
	return diff, changed, nil
}

func mergeName(kind resource.Type, record resource.Object) string {
	if kind == resource.People {
		return resource.NameText(record.Obj("primary_name"))
	}
	summary := kind.Summary().Detail(record)
	for _, key := range []string{"name", "title", "description", "desc", "page", "text"} {
		if name := summary.Str(key); name != "" {
			return name
		}
	}
	return ""
}
