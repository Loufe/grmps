package reconcile

import (
	"context"
	"fmt"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/observe"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
)

// CheckEntry is one checked step, guard, family or merge: the record, for a merge the record removed and the survivor it goes into, and its state, with the reason for a conflict and, for an uncertain merge, how to inspect it.
type CheckEntry struct {
	Step  int `json:"step,omitempty"`
	Merge int `json:"merge,omitempty"`
	resource.RecordRef
	Into     *resource.RecordRef `json:"into,omitempty"`
	State    string              `json:"state"`
	Message  string              `json:"message,omitempty"`
	Recovery []string            `json:"recovery,omitempty"`
}

// conflict marks the entry conflicting with err.
func (c *CheckEntry) conflict(err error) {
	c.State, c.Message = "conflict", err.Error()
}

// CheckReport is a live check of a saved plan: whether apply can resume, the plan's progress and identities, every entry checked, and its limits.
type CheckReport struct {
	Plan      string                               `json:"plan"`
	Ready     bool                                 `json:"ready"`
	Complete  bool                                 `json:"complete"`
	Completed int                                  `json:"completed"`
	Total     int                                  `json:"total"`
	Results   map[string]planmodel.ResultReference `json:"results"`
	Steps     []CheckEntry                         `json:"steps"`
	Guards    []CheckEntry                         `json:"guards"`
	Families  []CheckEntry                         `json:"families,omitzero"`
	Merges    []CheckEntry                         `json:"merges,omitzero"`
	Limits    planmodel.PlanLimits                 `json:"limits"`
	Work      planmodel.Work                       `json:"work"`
}

func (r CheckReport) RenderText(p *output.Layout) {
	p.Fields(output.Field("Plan", r.Plan), output.Field("Ready", r.Ready),
		output.Field("Complete", r.Complete), output.Field("Records completed", progressCount(r.Completed, r.Total)))
	renderCheckEntries(p, "Record steps", r.Steps)
	renderCheckEntries(p, "Guards", r.Guards)
	renderCheckEntries(p, "Families", r.Families)
	renderCheckEntries(p, "Merges", r.Merges)
	renderResults(p, r.Results)
	renderWork(p, r.Work, r.Limits)
}

func renderCheckEntries(p *output.Layout, label string, entries []CheckEntry) {
	if len(entries) == 0 {
		return
	}
	p.Section(label, len(entries), func(p *output.Layout) {
		for _, entry := range entries {
			p.Line(entry.TextLabel(), entry.State, entry.Message)
			if entry.Into != nil {
				p.Indent(func(p *output.Layout) { p.Line("Into", entry.Into.TextLabel()) })
			}
			for _, step := range entry.Recovery {
				p.Indent(func(p *output.Layout) { p.Line(step) })
			}
		}
	})
}

// checkReconciliationGuards reports each guard's state. Conflicts are changed or
// missing guarded records; the error reports only a failure to check them.
func checkReconciliationGuards(ctx context.Context, client *gramps.Client, guards []resource.RecordSnapshot) ([]CheckEntry, []error, error) {
	checks := []CheckEntry{}
	var conflicts []error
	groups := map[string][]string{}
	for _, guard := range guards {
		kind := guard.Type
		groups[kind.Name] = append(groups[kind.Name], guard.Record.Str("handle"))
	}
	records := map[string]resource.Object{}
	for _, kind := range resource.Types {
		fresh, err := resource.StoredBatch(ctx, client, kind, groups[kind.Name], nil, nil)
		if err != nil {
			return checks, nil, err
		}
		for handle, record := range fresh {
			records[kind.Name+"/"+handle] = record
		}
	}
	for i, guard := range guards {
		kind := guard.Type
		handle := guard.Record.Str("handle")
		observe.Emit(ctx, observe.Event{Kind: "progress", Phase: "reference_checks", Current: i + 1, Total: len(guards), Message: fmt.Sprintf("Check reference %d/%d: %s", i+1, len(guards), kind.Singular)})
		check := CheckEntry{RecordRef: resource.RefOf(kind, guard.Record), State: "verified"}
		current := records[kind.Name+"/"+handle]
		var err error
		if current != nil {
			field, compareErr := reconciliationSnapshotDifference(guard.Record, current, true)
			if compareErr != nil {
				return checks, conflicts, compareErr
			}
			if field != "" {
				err = fault.StaleReview(fmt.Errorf("guarded %s %s changed since preparation (field %s)", kind.Singular, handle, kind.Kind().FieldLabel(field)))
			}
		} else {
			err = fmt.Errorf("guarded %s %s is missing", kind.Singular, handle)
		}
		if err != nil {
			check.conflict(err)
			conflicts = append(conflicts, err)
		}
		checks = append(checks, check)
	}
	if len(guards) > 0 {
		observe.Emit(ctx, observe.Event{Kind: "progress", Phase: "reference_checks", Current: len(guards), Total: len(guards), Final: true, Message: fmt.Sprintf("Checked %d/%d references", len(guards), len(guards))})
	}
	return checks, conflicts, nil
}

// Check inspects live records without writes or progress saves.
// A matching unrecorded write is reported as applied and can be resumed safely.
// Conflicts are planned writes or guards that live records no longer permit;
// the error reports only a failure to complete the check.
func Check(ctx context.Context, client *gramps.Client, plan planmodel.Reconciliation) (CheckReport, []error, error) {
	return checkReconciliation(ctx, client, plan, true)
}

// Standalone checks verify the binding and staged originals; Apply verifies them before uploads.
func checkReconciliation(ctx context.Context, client *gramps.Client, plan planmodel.Reconciliation, audit bool) (CheckReport, []error, error) {
	defer observe.StartPhase(ctx, "preflight")()
	value := CheckReport{Completed: plan.Completed, Total: len(plan.Steps), Results: plan.Results, Steps: []CheckEntry{}, Guards: []CheckEntry{}, Limits: plan.Limits, Work: plan.Work()}
	// Clone before replaying owned family changes to preserve the caller's plan.
	plan, err := plan.Clone()
	if err != nil {
		return value, nil, err
	}
	if audit {
		if err := checkReconciliationBinding(ctx, client, plan); err != nil {
			return value, nil, err
		}
	}
	if plan.MergesStarted() {
		merges, conflicts, err := checkMerges(ctx, client, plan)
		value.Merges = merges
		value.Complete, value.Ready = err == nil, err == nil && len(conflicts) == 0
		return value, conflicts, err
	}
	plan, value.Families, err = familyState(ctx, client, plan)
	if err != nil {
		return value, nil, err
	}
	if audit {
		if err := checkReconciliationUploads(ctx, client, plan.Uploads); err != nil {
			return value, nil, err
		}
	}
	// Apply always checks guards just before record writes. Only uploads
	// can write earlier, so only they need a separate pre-upload check.
	var conflicts []error
	if audit || len(plan.Uploads) > 0 {
		value.Guards, conflicts, err = checkReconciliationGuards(ctx, client, plan.Guards)
		if err != nil {
			return value, conflicts, err
		}
	}
	steps, stepConflicts, err := checkReconciliationSteps(ctx, client, plan)
	value.Steps = steps
	conflicts = append(conflicts, stepConflicts...)
	if err != nil {
		return value, conflicts, err
	}
	if audit {
		merges, mergeConflicts, err := checkMerges(ctx, client, plan)
		conflicts = append(conflicts, mergeConflicts...)
		if err != nil {
			return value, conflicts, err
		}
		value.Merges = merges
	}
	value.Complete, value.Ready = true, len(conflicts) == 0
	return value, conflicts, nil
}

func checkReconciliationUploads(ctx context.Context, client *gramps.Client, uploads []planmodel.SavedUpload) error {
	for _, u := range uploads {
		original, err := inspectSavedUpload(ctx, u)
		if err != nil {
			return err
		}
		if u.Sent && u.Handle == "" {
			return fmt.Errorf("upload %s is uncertain; use reconcile recover-media before resuming", u.Placeholder)
		}
		if u.Handle != "" {
			if _, err := resource.VerifyMediaDigest(ctx, client, u.Handle, original); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkReconciliationSteps(ctx context.Context, client *gramps.Client, plan planmodel.Reconciliation) ([]CheckEntry, []error, error) {
	steps := []CheckEntry{}
	var conflicts []error
	records, err := readSavedRecords(ctx, client, plan.Steps[plan.Completed:])
	if err != nil {
		return steps, conflicts, err
	}
	primaryLookup := resource.NewLookup(client)
	for _, step := range plan.Steps {
		if step.Type == resource.Events {
			if err := primaryLookup.Remember(resource.Events, step.After); err != nil {
				return steps, conflicts, err
			}
		}
	}
	for i, step := range plan.Steps {
		kind := step.Type
		handle := step.After.Str("handle")
		observe.Emit(ctx, observe.Event{Kind: "progress", Phase: "step_checks", Current: i + 1, Total: len(plan.Steps), Message: fmt.Sprintf("Check step %d/%d: %s", i+1, len(plan.Steps), kind.Singular)})
		check := CheckEntry{Step: i + 1, RecordRef: resource.RefOf(kind, step.After), State: "ready"}
		current, present := records[kind.Name+"/"+handle]
		var conflict error
		switch {
		case i < plan.Completed:
			check.State = "completed"
		case present && matchesReconciliationPlanned(step.After, current):
			check.State = "applied"
		case step.Before == nil:
			if present {
				conflict = fmt.Errorf("step %d planned handle %s already exists with different content", i+1, handle)
			}
		case !present:
			conflict = fmt.Errorf("step %d update target is missing", i+1)
		default:
			field, err := reconciliationSnapshotDifference(step.Before, current, false)
			if err != nil {
				return steps, conflicts, err
			}
			if field != "" {
				conflict = fault.StaleReview(fmt.Errorf("step %d changed since preparation (field %s)", i+1, kind.Kind().FieldLabel(field)))
			}
		}
		if conflict == nil && check.State == "ready" && step.Before != nil && kind == resource.People {
			conflict = write.CheckPersonWrite(ctx, primaryLookup, step.After)
		}
		if conflict != nil {
			check.conflict(conflict)
			conflicts = append(conflicts, conflict)
		}
		steps = append(steps, check)
	}
	return steps, conflicts, nil
}
