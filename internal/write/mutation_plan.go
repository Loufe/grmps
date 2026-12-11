package write

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/schema"
)

func (o MutationInput) HasChanges() bool {
	return len(o.Input)+len(o.Fields)+len(o.Sets)+len(o.Adds)+len(o.Removes)+len(o.LinkAdds)+len(o.LinkRemoves)+len(o.LinkReplaces)+len(o.Attributes.Set)+len(o.Attributes.Remove) > 0 || o.OriginalURL != nil || o.Source != nil
}

func parseLinkOperations(options MutationInput) ([]resource.LinkOperation, error) {
	ops := []resource.LinkOperation{}
	for _, group := range []struct {
		action string
		inputs []string
	}{{"remove", options.LinkRemoves}, {"replace", options.LinkReplaces}, {"add", options.LinkAdds}} {
		for _, input := range group.inputs {
			op, err := resource.ParseLinkOperation(options.Kind, group.action, input)
			if err != nil {
				return nil, err
			}
			ops = append(ops, op)
		}
	}
	return ops, nil
}

// MutationInput supplies validated data to shared planners. An empty Ref creates
// a record. DryRun is consumed by command execution, never by these planners.
type MutationInput struct {
	Attributes                          resource.AttributeEdits
	Kind                                resource.Type
	Ref                                 string // Empty for creation.
	Input                               resource.Object
	Fields                              resource.Object
	Sets                                []string
	Adds, Removes                       []string
	LinkAdds, LinkRemoves, LinkReplaces []string
	OriginalURL                         *string
	Source                              *string
	DryRun                              bool
}

// MutationResult carries the planned/current record, of type Kind, and execution
// data separately from command rendering. Planning does not fill execution
// receipts. Record keeps the rendered form summaries read; Stored is the written result record
// in the server's native form. Preview is a dry run's document, like Result.Value.
type MutationResult struct {
	Kind    resource.Type
	Diff    []planmodel.RecordDiff
	Record  resource.Object
	Stored  resource.Object
	Preview output.Text
	Changes []resource.Object
	Linked  []Subject
	Outcome planmodel.Outcome
}

// MutationPlan orders guarded writes and identifies the workflow result record.
type MutationPlan struct {
	Result     MutationResult
	Steps      []Step
	RecordStep int // -1 when the result record itself is unchanged.
}

// PlannedRecord returns the result record after its planned edit, or the
// current record when the plan only changes related records.
func (plan MutationPlan) PlannedRecord() resource.Object {
	if i := plan.RecordStep; i >= 0 && i < len(plan.Steps) {
		return plan.Steps[i].After
	}
	return plan.Result.Record
}

// Complete reports an execution with the stored result record.
func (plan MutationPlan) Complete(execution Execution) MutationResult {
	result := plan.Result
	if i := plan.RecordStep; i >= 0 && i < len(execution.Records) {
		result.Stored = execution.Records[i]
		result.Record = Projected(plan.Steps[i].After, result.Stored)
	}
	result.Outcome, result.Diff = execution.Outcome, execution.Diff
	return result
}

// Raw is the result record as stored: the native record a write returned, or
// the current record when nothing was written.
func (r MutationResult) Raw() resource.Object {
	if r.Stored != nil {
		return r.Stored
	}
	return r.Record
}

func (o MutationInput) Patch() (resource.Object, error) {
	if err := o.Attributes.Validate(o.Kind); err != nil {
		return nil, err
	}
	if o.OriginalURL != nil {
		if o.Kind != resource.Citations {
			return nil, errors.New("original URL convenience input requires a citation")
		}
		if err := resource.ValidateOriginalURL(*o.OriginalURL); err != nil {
			return nil, err
		}
	}
	fields, err := resource.Clone(o.Fields)
	if err != nil {
		return nil, err
	}
	if o.Source != nil {
		if o.Kind != resource.Citations {
			return nil, errors.New("source convenience input requires a citation")
		}
		if fields == nil {
			fields = resource.Object{}
		}
		if _, supplied := fields["source_handle"]; !supplied {
			fields["source_handle"] = *o.Source
		}
	}
	patch, err := resource.MutationPatch(o.Kind, o.Input, fields, o.Sets)
	if err != nil {
		return nil, err
	}
	if o.Kind == resource.Citations && o.Ref == "" && patch.Str("source_handle") == "" {
		return nil, errors.New("citation creation requires --source or source_handle in --input/--set")
	}
	if o.Kind == resource.Events && o.Ref == "" && strings.TrimSpace(patch.Str("type")) == "" {
		return nil, errors.New("event creation requires --type or type in --input/--set")
	}
	if o.Kind == resource.Families && o.Ref == "" && patch["type"] == nil {
		patch["type"] = "Unknown"
	}
	for _, assignments := range [][]string{o.Adds, o.Removes} {
		for _, assignment := range assignments {
			if _, err := resource.ParseHandleListOperation(o.Kind, assignment); err != nil {
				return nil, err
			}
		}
	}
	ops, err := parseLinkOperations(o)
	if err != nil {
		return nil, err
	}
	if len(patch) == 0 && len(o.Adds)+len(o.Removes)+len(ops)+len(o.Attributes.Set)+len(o.Attributes.Remove) == 0 && o.OriginalURL == nil {
		return nil, errors.New("supply --input, --set, --add/--remove or a link operation")
	}
	if o.Ref == "" && !schema.CanCreateJSON(o.Kind.Kind()) {
		return nil, fmt.Errorf("%s creation requires a file upload; use media upload FILE", o.Kind.Name)
	}
	return patch, nil
}

// PlanMutation builds an owned patch without writing or changing lookup originals.
func PlanMutation(ctx context.Context, lookup *resource.Lookup, options MutationInput) (MutationPlan, error) {
	patch, err := options.Patch()
	if err != nil {
		return MutationPlan{}, err
	}
	return PlanPrepared(ctx, lookup, options, func(ctx context.Context, lookup *resource.Lookup, record resource.Object) (resource.Object, error) {
		return PrepareGenericMutation(ctx, lookup, options, record, patch)
	})
}

// PlanRecord lets attachment workflows select an existing record without patching it.
// Any supplied mutation options still go through ordinary patch validation.
func PlanRecord(ctx context.Context, lookup *resource.Lookup, options MutationInput) (MutationPlan, error) {
	if options.Ref != "" && !options.HasChanges() {
		record, err := lookup.Find(ctx, options.Kind, options.Ref)
		return MutationPlan{Result: MutationResult{Kind: options.Kind, Record: record}, RecordStep: -1}, err
	}
	return PlanMutation(ctx, lookup, options)
}

// PlanPrepared passes an owned record to a transform, checks identity/primary
// guards and omits no-op writes. The supplied concrete lookup retains originals.
func PlanPrepared(ctx context.Context, lookup *resource.Lookup, options MutationInput, prepare func(context.Context, *resource.Lookup, resource.Object) (resource.Object, error)) (MutationPlan, error) {
	var before resource.Object
	var err error
	if options.Ref != "" {
		before, err = lookup.Find(ctx, options.Kind, options.Ref)
		if err != nil {
			return MutationPlan{}, err
		}
	}
	base, err := resource.Clone(before)
	if err != nil {
		return MutationPlan{}, err
	}
	if base == nil {
		base = resource.Object{}
	}
	after, err := prepare(ctx, lookup, base)
	if err != nil {
		return MutationPlan{}, err
	}
	if options.Kind == resource.People {
		if !reflect.DeepEqual(before["attribute_list"], after["attribute_list"]) {
			if err := lookup.CheckPersonExternalIdentities(ctx, before, after); err != nil {
				return MutationPlan{}, err
			}
		}
		if err := resource.ProtectPrimaryEvents(before, after); err != nil {
			return MutationPlan{}, err
		}
	}
	if before == nil {
		if err := initializeRecord(options.Kind, after); err != nil {
			return MutationPlan{}, err
		}
	}
	after, err = resource.Clone(after)
	if err != nil {
		return MutationPlan{}, err
	}
	changes := resource.Changes(before, after)
	plan := MutationPlan{Result: MutationResult{Kind: options.Kind, Record: before, Changes: changes}, Steps: []Step{}, RecordStep: -1}
	if before == nil {
		step, err := Create(options.Kind, after)
		if err != nil {
			return MutationPlan{}, err
		}
		plan.Steps, plan.RecordStep = append(plan.Steps, step), 0
	} else if len(changes) > 0 {
		plan.Steps, plan.RecordStep = append(plan.Steps, Step{Type: options.Kind, Before: before, After: after, Ref: options.Ref}), 0
	}
	return plan, nil
}

func PrepareGenericMutation(ctx context.Context, lookup *resource.Lookup, options MutationInput, record, patch resource.Object) (resource.Object, error) {
	if err := resource.ResolveReferences(ctx, lookup, patch, resource.Type{}); err != nil {
		return nil, err
	}
	after, err := resource.ApplyPatch(options.Kind, record, patch)
	if err != nil {
		return nil, err
	}
	if err := resource.ApplyHandleListOperations(ctx, lookup, options.Kind, after, options.Adds, options.Removes); err != nil {
		return nil, err
	}
	ops, err := parseLinkOperations(options)
	if err != nil {
		return nil, err
	}
	if err := resource.ApplyLinkOperations(ctx, lookup, after, ops); err != nil {
		return nil, err
	}
	if options.OriginalURL != nil {
		if err := resource.SetOriginalURL(after, *options.OriginalURL); err != nil {
			return nil, err
		}
	}
	if err := resource.EditAttributes(options.Kind, after, options.Attributes); err != nil {
		return nil, err
	}
	if field, err := resource.MissingField(options.Kind, record, after); err != nil {
		return nil, err
	} else if field != "" {
		return nil, fmt.Errorf("list replacement omitted stored field %s; preserve retained reference metadata", field)
	}
	return after, nil
}

func initializeRecord(kind resource.Type, after resource.Object) error {
	after["_class"] = resource.Class(kind)
	if kind == resource.People {
		if !resource.HasPersonName(after.Obj("primary_name")) {
			return errors.New("person creation needs given names or a surname in primary_name")
		}
		if after["gender"] == nil {
			after["gender"] = json.Number("2")
		}
		if name := after.Obj("primary_name"); name["type"] == nil {
			name["type"] = "Birth Name"
		}
	}
	if kind == resource.Notes && strings.TrimSpace(after.Obj("text").Str("string")) == "" {
		return errors.New("note text is empty")
	}
	return nil
}
