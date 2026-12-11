package write

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
)

// EventLinks plans native participation metadata separately for each subject.
type EventLinks []planmodel.EventLinkInput

func (links EventLinks) Validate() error {
	for _, link := range links {
		if _, supplied := link.Input["role"]; supplied && strings.TrimSpace(link.Input.Str("role")) == "" {
			return fault.InvalidInput(errors.New("event role cannot be empty"))
		}
		if link.Primary != "" && link.Primary != "birth" && link.Primary != "death" {
			return fault.InvalidInput(errors.New("--primary must be birth or death"))
		}
		target, _, err := resource.ParseTarget(link.To)
		if err != nil || !target.HasEvents() {
			return fault.InvalidInput(fmt.Errorf("event subject %q must be person:ID or family:ID", link.To))
		}
		if link.Primary != "" && target != resource.People {
			return fault.InvalidInput(errors.New("primary birth/death selections require person subjects"))
		}
		if _, found := link.Input["ref"]; found {
			return fault.InvalidInput(errors.New("event link input must omit ref; the event supplies its target"))
		}
	}
	return nil
}

func defaultEventRole(kind resource.Type, owner resource.Object, event string) (string, error) {
	if kind == resource.People {
		return "Primary", nil
	}
	role := ""
	refs, _, err := owner.ObjectsField("event_ref_list")
	if err != nil {
		return "", err
	}
	for _, ref := range refs {
		if ref.Str("ref") != event {
			continue
		}
		current, _ := ref["role"].(string)
		if strings.TrimSpace(current) == "" || role != "" && current != role {
			return "", fault.Ambiguous(errors.New("the family has multiple or unknown roles for this event; specify the role"))
		}
		role = current
	}
	if role == "" {
		return "Family", nil
	}
	return role, nil
}

func eventLinkSteps(ctx context.Context, lookup *resource.Lookup, event resource.Object, links EventLinks) ([]Step, []Subject, error) {
	edits := StepEdits{}
	linked := []Subject{}
	seen := map[string]bool{}
	for _, link := range links {
		kind, before, err := lookup.Target(ctx, link.To)
		if err != nil {
			return nil, nil, err
		}
		input, err := resource.Clone(link.Input)
		if err != nil {
			return nil, nil, err
		}
		if input == nil {
			input = resource.Object{}
		}

		if err := resource.ResolveReferences(ctx, lookup, input, resource.Type{}); err != nil {
			return nil, nil, err
		}
		if err := edits.Apply(kind, link.To, before, func(after resource.Object) error {
			if _, supplied := input["role"]; !supplied {
				role, err := defaultEventRole(kind, after, event.Str("handle"))
				if err != nil {
					return err
				}
				input["role"] = role
			}
			return resource.AttachEvent(after, event, input, link.Primary)
		}); err != nil {
			return nil, nil, err
		}
		key := kind.Name + "/" + before.Str("handle")
		if !seen[key] {
			linked = append(linked, Subject{Ref: link.To, Kind: kind, Record: before})
			seen[key] = true
		}
	}
	return edits.changed(), linked, nil
}

// PlanEvent adds event participation to a planned mutation.
func (m PreparedMutation) PlanEvent(ctx context.Context, lookup *resource.Lookup, links EventLinks) (MutationPlan, error) {
	if err := links.Validate(); err != nil {
		return MutationPlan{}, err
	}
	return m.planEvent(ctx, lookup, links)
}

func (m PreparedMutation) planEvent(ctx context.Context, lookup *resource.Lookup, links EventLinks) (MutationPlan, error) {
	plan, err := m.Plan(ctx, lookup)
	if err != nil {
		return MutationPlan{}, err
	}
	steps, linked, err := eventLinkSteps(ctx, lookup, plan.PlannedRecord(), links)
	if err != nil {
		return MutationPlan{}, err
	}
	plan.Steps = append(plan.Steps, steps...)
	plan.Result.Linked = linked
	return plan, nil
}

// EventCreate creates an event over the generic creation and links it to the
// people or families in Links.
type EventCreate struct {
	MutationInput

	Links EventLinks
}

// Prepare validates the creation and its links without contacting the server.
func (o EventCreate) Prepare() (func(context.Context, Runtime) (MutationResult, error), error) {
	if o.Kind != resource.Events || o.Ref != "" {
		return nil, fault.InvalidInput(errors.New("event creation requires event mutation options without a record reference"))
	}
	if err := o.Links.Validate(); err != nil {
		return nil, err
	}
	mutation, err := o.MutationInput.Prepare()
	if err != nil {
		return nil, err
	}
	links := slices.Clone(o.Links)
	for i := range links {
		links[i].Input, err = resource.Clone(links[i].Input)
		if err != nil {
			return nil, err
		}
	}
	return func(ctx context.Context, runtime Runtime) (MutationResult, error) {
		plan, err := mutation.planEvent(ctx, resource.NewLookup(runtime.Client()), links)
		if err != nil {
			return MutationResult{}, err
		}
		return runtime.ApplyMutationPlan(ctx, plan, mutation.dryRun)
	}, nil
}

// EventAttach links the existing Event to the people or families in Links,
// keeping their other event references.
type EventAttach struct {
	Event  string
	Links  EventLinks
	DryRun bool
}

// Validate checks the event and links without contacting the server.
func (o EventAttach) Validate() error {
	if o.Event == "" || len(o.Links) == 0 {
		return fault.InvalidInput(errors.New("supply an event and at least one subject"))
	}
	return o.Links.Validate()
}

// AttachEvent links the event, or previews the links with DryRun.
func (runtime Runtime) AttachEvent(ctx context.Context, options EventAttach) (MutationResult, error) {
	if err := options.Validate(); err != nil {
		return MutationResult{}, err
	}
	mutation := PreparedMutation{kind: resource.Events, ref: options.Event}
	plan, err := mutation.planEvent(ctx, resource.NewLookup(runtime.Client()), options.Links)
	if err != nil {
		return MutationResult{}, err
	}
	return runtime.ApplyMutationPlan(ctx, plan, options.DryRun)
}

// PlanEventTransfer moves one complete event reference between subjects: its
// role, privacy, notes, attributes with their citations and unknown metadata
// stay exact. Both subjects become ordinary guarded updates whose stored
// states are verified, so resuming a plan never repeats the move.
func PlanEventTransfer(ctx context.Context, lookup *resource.Lookup, op planmodel.Operation) (MutationPlan, error) {
	transfer := *op.Transfer
	event, err := lookup.Find(ctx, resource.Events, op.Ref)
	if err != nil {
		return MutationPlan{}, err
	}
	handle := event.Str("handle")
	fromKind, from, err := lookup.Target(ctx, transfer.From)
	if err != nil {
		return MutationPlan{}, err
	}
	toKind, to, err := lookup.Target(ctx, transfer.To)
	if err != nil {
		return MutationPlan{}, err
	}
	if fromKind.Name == toKind.Name && from.Str("handle") == to.Str("handle") {
		return MutationPlan{}, fault.InvalidInput(fmt.Errorf("transfer needs two different subjects"))
	}
	var moved resource.Object
	for _, ref := range resource.List(from["event_ref_list"]) {
		if ref.Str("ref") != handle || transfer.Role != "" && ref.Str("role") != transfer.Role {
			continue
		}
		if moved != nil {
			return MutationPlan{}, fault.Ambiguous(fmt.Errorf("%s references event %s more than once; select the reference with role", transfer.From, op.Ref))
		}
		moved = ref
	}
	if moved == nil {
		return MutationPlan{}, fault.InvalidInput(fmt.Errorf("%s has no matching reference to event %s", transfer.From, op.Ref))
	}
	role := moved.Str("role")
	if err := resource.ValidateEventSelection(event.Str("type"), role, transfer.Primary); err != nil {
		return MutationPlan{}, err
	}
	fromAfter, err := resource.Clone(from)
	if err != nil {
		return MutationPlan{}, err
	}
	if err := unlinkEvent(ctx, lookup, EventUnlinkOptions{Role: role, ClearPrimary: transfer.ClearPrimary}, handle, from, fromAfter); err != nil {
		return MutationPlan{}, fmt.Errorf("%s: %w", transfer.From, err)
	}
	toAfter, err := resource.Clone(to)
	if err != nil {
		return MutationPlan{}, err
	}
	refs, _, err := toAfter.ArrayField("event_ref_list")
	if err != nil {
		return MutationPlan{}, err
	}
	index := -1
	for i, ref := range resource.List(to["event_ref_list"]) {
		if ref.Str("ref") == handle && ref.Str("role") == role {
			if !reflect.DeepEqual(ref, moved) {
				return MutationPlan{}, fault.InvalidInput(fmt.Errorf("%s already references event %s as %s with different metadata; reconcile the references first", transfer.To, op.Ref, role))
			}
			index = i
		}
	}
	if index < 0 {
		copy, err := resource.Clone(moved)
		if err != nil {
			return MutationPlan{}, err
		}
		index = len(refs)
		toAfter["event_ref_list"] = append(refs, map[string]any(copy))
	}
	if transfer.Primary != "" {
		if err := resource.SelectPrimaryEventReference(toAfter, transfer.Primary, index); err != nil {
			return MutationPlan{}, err
		}
	}
	plan := MutationPlan{Result: MutationResult{Kind: resource.Events, Record: event, Linked: []Subject{{Ref: transfer.To, Kind: toKind, Record: to}}}, Steps: []Step{}, RecordStep: -1}
	for _, subject := range []Step{{Type: fromKind, Before: from, After: fromAfter, Ref: transfer.From}, {Type: toKind, Before: to, After: toAfter, Ref: transfer.To}} {
		if len(resource.Changes(subject.Before, subject.After)) > 0 {
			plan.Steps = append(plan.Steps, subject)
		}
	}
	return plan, nil
}

// EventUnlinkOptions detach Event from each subject in From, or clear the
// Primary birth/death selections of the listed people when Primary is set.
type EventUnlinkOptions struct {
	Event, Role, Primary           string
	From                           []string
	AllRoles, ClearPrimary, DryRun bool
}

func (o EventUnlinkOptions) Validate() error {
	if len(o.From) == 0 {
		return fault.InvalidInput(errors.New("supply at least one --from person:ID or family:ID"))
	}
	if o.Primary == "" {
		if o.Event == "" {
			return fault.InvalidInput(errors.New("supply an event"))
		}
		if strings.TrimSpace(o.Role) == "" {
			return fault.InvalidInput(errors.New("event role cannot be empty"))
		}
	}
	for _, ref := range o.From {
		t, _, err := resource.ParseTarget(ref)
		if err != nil || !t.HasEvents() {
			return fault.InvalidInput(fmt.Errorf("event subject %q must be person:ID or family:ID", ref))
		}
		if o.Primary != "" && t != resource.People {
			return fault.InvalidInput(errors.New("clearing primary selections requires a person"))
		}
	}
	return nil
}

// planEventUnlink resolves every subject before planning. It returns steps for
// changed subjects and the planned state of every distinct subject.
func planEventUnlink(ctx context.Context, lookup *resource.Lookup, o EventUnlinkOptions) (resource.Object, []Step, []Subject, error) {
	if err := o.Validate(); err != nil {
		return nil, nil, nil, err
	}
	event := resource.Object{}
	if o.Primary == "" {
		var err error
		event, err = lookup.Find(ctx, resource.Events, o.Event)
		if err != nil {
			return nil, nil, nil, err
		}
	}
	steps := []Step{}
	subjects := []Subject{}
	seen := map[string]bool{}
	for _, ref := range o.From {
		kind, before, err := lookup.Target(ctx, ref)
		if err != nil {
			return nil, nil, nil, err
		}
		key := kind.Name + "/" + before.Str("handle")
		if seen[key] {
			continue
		}
		seen[key] = true
		step, err := editStep(kind, ref, before, func(after resource.Object) error {
			return unlinkEvent(ctx, lookup, o, event.Str("handle"), before, after)
		})
		if err != nil {
			return nil, nil, nil, fmt.Errorf("%s: %w", ref, err)
		}
		subjects = append(subjects, Subject{Ref: ref, Kind: kind, Record: step.After})
		if step.changed() {
			steps = append(steps, step)
		}
	}
	return event, steps, subjects, nil
}

func unlinkEvent(ctx context.Context, lookup *resource.Lookup, o EventUnlinkOptions, event string, before, after resource.Object) error {
	if o.Primary != "" {
		return clearPrimary(ctx, lookup, after, o.Primary)
	}
	if err := resource.DetachEvent(after, event, o.Role, o.AllRoles, o.ClearPrimary); err != nil || !o.ClearPrimary {
		return err
	}
	for _, primary := range []string{"birth", "death"} {
		field := primary + "_ref_index"
		if before.Str(field) != "-1" && after.Str(field) == "-1" {
			if err := clearPrimary(ctx, lookup, after, primary); err != nil {
				return err
			}
		}
	}
	return nil
}

// clearPrimary demotes the record's Primary vital events after reading them.
func clearPrimary(ctx context.Context, lookup *resource.Lookup, record resource.Object, primary string) error {
	handles := []string{}
	for _, ref := range resource.List(record["event_ref_list"]) {
		if ref.Str("role") == "Primary" {
			handles = append(handles, ref.Str("ref"))
		}
	}
	kind := resource.Events
	if err := lookup.Batch(ctx, kind, handles); err != nil {
		return err
	}
	events := map[string]resource.Object{}
	for _, handle := range handles {
		event, err := lookup.ByHandle(ctx, kind, handle)
		if err != nil {
			return err
		}
		events[handle] = event
	}
	return resource.ClearPrimaryEvent(record, primary, events)
}

func (runtime Runtime) UnlinkEvent(ctx context.Context, o EventUnlinkOptions) (Result, error) {
	event, steps, subjects, err := planEventUnlink(ctx, resource.NewLookup(runtime.Client()), o)
	if err != nil {
		return Result{}, err
	}
	if o.DryRun {
		preview, err := Preview(steps)
		return Result{Value: preview}, err
	}
	execution, err := runtime.Execute(ctx, steps)
	if err != nil {
		return Result{}, err
	}
	records := make([]resource.Object, len(subjects))
	for i, subject := range subjects {
		records[i] = subject.Record
		for _, current := range execution.Records {
			if current.Str("handle") == subject.Record.Str("handle") {
				records[i] = current
				break
			}
		}
	}
	value := EventUnlinkResult{EventHandle: event.Str("handle"), EventID: event.Str("gramps_id"), Subjects: SubjectReferences(subjects), Primary: o.Primary}
	return Result{Value: value, Record: resource.Object{"records": records}, Outcome: execution.Outcome, Diff: execution.Diff}, nil
}

// EventUnlinkResult names the event unlinked, when one was, the records it was unlinked from and the primary selection cleared.
type EventUnlinkResult struct {
	EventHandle string   `json:"event_handle,omitempty"`
	EventID     string   `json:"event_id,omitempty"`
	Subjects    []string `json:"subjects"`
	Primary     string   `json:"primary"`
}

func (r EventUnlinkResult) RenderText(p *output.Layout) {
	if r.Primary != "" {
		p.Line("Clear primary events")
		p.Fields(output.Field("Selection", r.Primary))
	} else {
		p.Line("Unlink event", r.EventID)
	}
	RenderLinkedSubjects(p, "Subjects", r.Subjects)
}
