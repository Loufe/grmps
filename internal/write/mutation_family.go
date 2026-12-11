package write

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
)

// FamilyMembers supplies native parent/child creation data independently of flags.
type FamilyMembers struct {
	Father, Mother, FatherRelation, MotherRelation string
	Children, ChildCitations, ChildNotes           []string
}

// FamilyCreate creates a family over the generic creation with its Members,
// each gaining the matching link to the family.
type FamilyCreate struct {
	MutationInput

	Members FamilyMembers
}

// FamilyChildInput adds, replaces or removes the Child link of family Ref;
// the child's own parent family link follows.
type FamilyChildInput struct {
	Ref, Child, Action string
	Input, Match       resource.Object
	DryRun             bool
}

// FamilyParentInput sets or clears the family's parents; a nil parent is
// unchanged. Each parent's own family link follows.
type FamilyParentInput struct {
	Ref            string
	Father, Mother *string
	DryRun         bool
}

func (o FamilyMembers) Validate() error {
	if len(o.Children) == 0 && len(o.ChildCitations)+len(o.ChildNotes) > 0 {
		return fault.InvalidInput(errors.New("child evidence requires at least one --child"))
	}
	if len(o.Children) > 0 && (strings.TrimSpace(o.FatherRelation) == "" || strings.TrimSpace(o.MotherRelation) == "") {
		return fault.InvalidInput(errors.New("child relationships cannot be empty"))
	}
	return nil
}

func (m PreparedMutation) planFamilyCreate(ctx context.Context, lookup *resource.Lookup, members FamilyMembers) (MutationPlan, error) {
	plan, err := m.Plan(ctx, lookup)
	if err != nil {
		return MutationPlan{}, err
	}
	people := resource.People
	parentHandles := []string{"", ""}
	for i, ref := range []string{members.Father, members.Mother} {
		if ref == "" {
			continue
		}
		person, err := lookup.Find(ctx, people, ref)
		if err != nil {
			return MutationPlan{}, err
		}
		parentHandles[i] = person.Str("handle")
	}
	childHandles := []string{}
	seen := map[string]bool{}
	for _, ref := range members.Children {
		person, err := lookup.Find(ctx, people, ref)
		if err != nil {
			return MutationPlan{}, err
		}
		handle := person.Str("handle")
		if !seen[handle] {
			seen[handle] = true
			childHandles = append(childHandles, handle)
		}
	}
	citations, err := lookup.Handles(ctx, resource.Citations, members.ChildCitations)
	if err != nil {
		return MutationPlan{}, err
	}
	notes, err := lookup.Handles(ctx, resource.Notes, members.ChildNotes)
	if err != nil {
		return MutationPlan{}, err
	}
	links, err := resource.NewFamilyMembers(parentHandles[0], parentHandles[1], childHandles, members.FatherRelation, members.MotherRelation, citations, notes)
	if err != nil {
		return MutationPlan{}, err
	}
	family := plan.Steps[0].After
	for key, value := range links {
		family[key] = value
	}
	family, err = resource.Clone(family)
	if err != nil {
		return MutationPlan{}, err
	}
	plan.Steps[0].After = family
	plan.Result.Changes = resource.Changes(nil, family)
	return plan, nil
}

// FamilyChildEdit holds validated child link patches.
type FamilyChildEdit struct {
	ref, child, action string
	match, value       resource.Object
	dryRun             bool
}

// Prepare validates the child edit without contacting the server.
func (o FamilyChildInput) Prepare() (FamilyChildEdit, error) {
	if o.Ref == "" || o.Child == "" {
		return FamilyChildEdit{}, fault.InvalidInput(errors.New("supply a family and child"))
	}
	if o.Action != "add" && o.Action != "remove" && o.Action != "replace" {
		return FamilyChildEdit{}, fault.InvalidInput(fmt.Errorf("invalid child action %s", o.Action))
	}
	if _, exists := o.Match["ref"]; exists {
		return FamilyChildEdit{}, fault.InvalidInput(errors.New("--match ref is supplied by the child argument"))
	}
	if o.Action == "replace" && len(o.Input) == 0 {
		return FamilyChildEdit{}, fault.InvalidInput(errors.New("replace-child requires --input"))
	}
	if o.Action != "replace" && o.Input["ref"] != nil {
		return FamilyChildEdit{}, fault.InvalidInput(errors.New("only replace-child may change ref in --input"))
	}
	value, err := resource.ChildPatch(o.Input)
	if err != nil {
		return FamilyChildEdit{}, fault.InvalidInput(err)
	}
	match, err := resource.ChildPatch(o.Match)
	if err != nil {
		return FamilyChildEdit{}, fault.InvalidInput(err)
	}
	return FamilyChildEdit{ref: o.Ref, child: o.Child, action: o.Action, match: match, value: value, dryRun: o.DryRun}, nil
}

func (edit FamilyChildEdit) plan(ctx context.Context, lookup *resource.Lookup) (MutationPlan, error) {
	return planFamilyMembership(ctx, lookup, edit.ref, "parent_family_list", func(ctx context.Context, lookup *resource.Lookup, family resource.Object) error {
		child, err := lookup.Find(ctx, resource.People, edit.child)
		if err != nil {
			return err
		}
		match, err := resource.Clone(edit.match)
		if err != nil {
			return err
		}
		value, err := resource.Clone(edit.value)
		if err != nil {
			return err
		}
		for _, patch := range []resource.Object{match, value} {
			if err := resource.ResolveReferences(ctx, lookup, patch, resource.People); err != nil {
				return err
			}
		}
		// Only caller-provided references need resolution. A derived native
		// handle may also be another person's ID, so assign it afterward.
		match["ref"] = child.Str("handle")
		if edit.action == "add" {
			value["ref"] = child.Str("handle")
		}
		return resource.EditChild(family, edit.action, match, value)
	})
}

func (o FamilyParentInput) Validate() error {
	if o.Ref == "" || o.Father == nil && o.Mother == nil {
		return fault.InvalidInput(errors.New("supply a family and --father or --mother; empty clears a position"))
	}
	return nil
}

func familyPersonSteps(ctx context.Context, lookup *resource.Lookup, family string, members []planmodel.FamilyPerson) ([]Step, error) {
	handles := make([]string, len(members))
	for i, member := range members {
		handles[i] = member.Handle
	}
	if err := lookup.Batch(ctx, resource.People, handles); err != nil {
		return nil, err
	}
	steps := []Step{}
	for _, member := range members {
		handle, list := member.Handle, member.List
		person, err := lookup.ByHandle(ctx, resource.People, handle)
		if err != nil {
			return nil, err
		}
		add, remove := []string{}, []string{}
		if member.Present {
			add = append(add, family)
		} else {
			remove = append(remove, family)
		}
		ref := person.Str("gramps_id")
		if ref == "" {
			ref = handle
		}
		step, err := editStep(resource.People, "person:"+ref, person, func(after resource.Object) error {
			return resource.EditHandleList(after, list, add, remove)
		})
		if err != nil {
			return nil, err
		}
		if step.changed() {
			steps = append(steps, step)
		}
	}
	return steps, nil
}

// assignFamilyParents sets each supplied parent; an empty reference clears it
// and a nil reference leaves it unchanged.
func assignFamilyParents(ctx context.Context, lookup *resource.Lookup, family resource.Object, father, mother *string) error {
	for _, parent := range []struct {
		field string
		ref   *string
	}{{"father_handle", father}, {"mother_handle", mother}} {
		if parent.ref == nil {
			continue
		}
		family[parent.field] = ""
		if *parent.ref != "" {
			person, err := lookup.Find(ctx, resource.People, *parent.ref)
			if err != nil {
				return err
			}
			family[parent.field] = person.Str("handle")
		}
	}
	return nil
}

func planFamilyParents(ctx context.Context, lookup *resource.Lookup, options FamilyParentInput) (MutationPlan, error) {
	if err := options.Validate(); err != nil {
		return MutationPlan{}, err
	}
	return planFamilyMembership(ctx, lookup, options.Ref, "family_list", func(ctx context.Context, lookup *resource.Lookup, family resource.Object) error {
		if err := assignFamilyParents(ctx, lookup, family, options.Father, options.Mother); err != nil {
			return err
		}
		return resource.ValidateFamilyParents(family)
	})
}

func planFamilyMembership(ctx context.Context, lookup *resource.Lookup, ref, list string, edit func(context.Context, *resource.Lookup, resource.Object) error) (MutationPlan, error) {
	plan, err := PlanPrepared(ctx, lookup, MutationInput{Kind: resource.Families, Ref: ref}, func(ctx context.Context, lookup *resource.Lookup, family resource.Object) (resource.Object, error) {
		return family, edit(ctx, lookup, family)
	})
	if err != nil {
		return MutationPlan{}, err
	}
	before, after := plan.Result.Record, plan.PlannedRecord()
	members := planmodel.FamilyMembershipTargets(before, after)
	members = slices.DeleteFunc(members, func(member planmodel.FamilyPerson) bool { return member.List != list })
	reciprocal, err := familyPersonSteps(ctx, lookup, after.Str("handle"), members)
	if err != nil {
		return MutationPlan{}, err
	}
	// A family write updates its members' links on the server; only an
	// unchanged family needs separate person writes to repair them.
	if plan.RecordStep < 0 {
		plan.Steps = reciprocal
	}
	return plan, nil
}

func PlanSavedFamilies(ctx context.Context, lookup *resource.Lookup, ops []planmodel.Operation) ([]planmodel.SavedFamily, error) {
	var families []planmodel.SavedFamily
	positions := map[string]int{}
	for _, op := range ops {
		if op.Family == nil {
			continue
		}
		ref := op.Ref
		if ref == "" {
			ref = "$" + op.Key
		}
		family, err := lookup.Find(ctx, resource.Families, ref)
		if err != nil {
			return nil, err
		}
		handle := family.Str("handle")
		i, exists := positions[handle]
		if !exists {
			i = len(families)
			positions[handle] = i
			before, err := resource.Clone(family)
			if err != nil {
				return nil, err
			}
			families = append(families, planmodel.SavedFamily{Before: before, After: family})
		} else {
			family = families[i].After
		}
		if err := assignFamilyParents(ctx, lookup, family, op.Family.Father, op.Family.Mother); err != nil {
			return nil, err
		}
		for _, input := range op.Family.Children {
			child, err := resource.ChildPatch(input)
			if err != nil {
				return nil, err
			}
			if child.Str("ref") == "" {
				return nil, fmt.Errorf("family child requires ref")
			}
			if err := resource.ResolveReferences(ctx, lookup, child, resource.People); err != nil {
				return nil, err
			}
			if err := resource.EditChild(family, "add", resource.Object{"ref": child.Str("ref")}, child); err != nil {
				return nil, err
			}
		}
		if err := resource.ValidateFamilyParents(family); err != nil {
			return nil, err
		}
		for _, field := range []string{"father_handle", "mother_handle"} {
			if family.Str(field) == "" {
				family[field] = ""
			}
		}
		if family["child_ref_list"] == nil {
			family["child_ref_list"] = []any{}
		}
		families[i].After = family
	}
	kept := []planmodel.SavedFamily{}
	for _, family := range families {
		if len(resource.Changes(family.Before, family.After)) == 0 {
			continue
		}
		family.People = planmodel.FamilyMembershipTargets(family.Before, family.After)
		handles := make([]string, len(family.People))
		for i, person := range family.People {
			handles[i] = person.Handle
		}
		if err := lookup.Batch(ctx, resource.People, handles); err != nil {
			return nil, err
		}
		kept = append(kept, family)
	}
	return kept, nil
}

// Prepare validates the creation and its members without contacting the server.
func (o FamilyCreate) Prepare() (func(context.Context, Runtime) (MutationResult, error), error) {
	if o.Kind != resource.Families || o.Ref != "" {
		return nil, fault.InvalidInput(errors.New("family creation requires family mutation options without a record reference"))
	}
	members := o.Members
	if err := members.Validate(); err != nil {
		return nil, err
	}
	mutation, err := o.MutationInput.Prepare()
	if err != nil {
		return nil, err
	}
	members.Children = slices.Clone(members.Children)
	members.ChildCitations = slices.Clone(members.ChildCitations)
	members.ChildNotes = slices.Clone(members.ChildNotes)
	return func(ctx context.Context, runtime Runtime) (MutationResult, error) {
		plan, err := mutation.planFamilyCreate(ctx, resource.NewLookup(runtime.Client()), members)
		if err != nil {
			return MutationResult{}, err
		}
		return runtime.ApplyMutationPlan(ctx, plan, mutation.dryRun)
	}, nil
}

// Run changes the child link and its reciprocal, or previews them.
func (edit FamilyChildEdit) Run(ctx context.Context, runtime Runtime) (MutationResult, error) {
	plan, err := edit.plan(ctx, resource.NewLookup(runtime.Client()))
	if err != nil {
		return MutationResult{}, err
	}
	return runtime.ApplyMutationPlan(ctx, plan, edit.dryRun)
}

// ReorderFamilyChildren changes only the order of complete child references.
func (runtime Runtime) ReorderFamilyChildren(ctx context.Context, family string, children []string, review Review) (MutationResult, error) {
	review.Required = true
	return runtime.ApplyReviewedMutation(ctx, review, "family or its child links changed since review", func(ctx context.Context, client *gramps.Client) (MutationPlan, string, error) {
		options := MutationInput{Kind: resource.Families, Ref: family}
		plan, err := PlanPrepared(ctx, resource.NewLookup(client), options, func(ctx context.Context, lookup *resource.Lookup, record resource.Object) (resource.Object, error) {
			handles, err := lookup.Handles(ctx, resource.People, children)
			if err != nil {
				return nil, err
			}
			if len(handles) != len(children) {
				return nil, fault.InvalidInput(errors.New("list each child once"))
			}
			return record, resource.ReorderChildReferences(record, handles)
		})
		if err != nil {
			return plan, "", err
		}
		hash, err := MutationReviewHash(ctx, client, plan)
		return plan, hash, err
	})
}

// SetFamilyParents changes the parents and their reciprocal links, or
// previews them with DryRun.
func (runtime Runtime) SetFamilyParents(ctx context.Context, options FamilyParentInput) (MutationResult, error) {
	plan, err := planFamilyParents(ctx, resource.NewLookup(runtime.Client()), options)
	if err != nil {
		return MutationResult{}, err
	}
	return runtime.ApplyMutationPlan(ctx, plan, options.DryRun)
}
