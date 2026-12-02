package write

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
)

func validateCitationSubjects(refs []string) error {
	if len(refs) == 0 {
		return fault.InvalidInput(errors.New("supply at least one record as TYPE:ID[/PATH]"))
	}
	for _, ref := range refs {
		if _, _, _, err := resource.CitationSubject(ref); err != nil {
			return fault.InvalidInput(err)
		}
	}
	return nil
}

// citationLinkSteps adds the citation to each named record or evidence list,
// or removes it when detach is set.
func citationLinkSteps(ctx context.Context, lookup *resource.Lookup, handle string, refs []string, detach bool) ([]Step, []Subject, error) {
	add, remove := []string{handle}, []string(nil)
	if detach {
		add, remove = nil, add
	}
	var edits StepEdits
	linked := []Subject{}
	seen := map[string]bool{}
	for _, ref := range refs {
		kind, id, path, err := resource.CitationSubject(ref)
		if err != nil {
			return nil, nil, err
		}
		before, err := lookup.Find(ctx, kind, id)
		if err != nil {
			return nil, nil, err
		}
		key := kind.Name + "/" + before.Str("handle")
		if seen[key+"/"+path] {
			continue
		}
		seen[key+"/"+path] = true
		if err := edits.Apply(kind, ref, before, func(after resource.Object) error {
			return resource.EditHandleList(after, path, add, remove)
		}); err != nil {
			return nil, nil, err
		}
		linked = append(linked, Subject{Ref: ref, Kind: kind, Record: before})
	}
	return edits.changed(), linked, nil
}

// PlanEvidence shares creation, patching and attachment planning
// between standalone commands and saved reconciliation workflows.
func PlanEvidence(ctx context.Context, lookup *resource.Lookup, options MutationInput, to []string) (MutationPlan, error) {
	plan, err := PlanRecord(ctx, lookup, options)
	if err != nil {
		return MutationPlan{}, err
	}
	record := plan.Result.Record
	if plan.RecordStep >= 0 {
		record = plan.Steps[plan.RecordStep].After
	}
	switch options.Kind {
	case resource.Citations:
		links, linked, err := citationLinkSteps(ctx, lookup, record.Str("handle"), to, false)
		if err != nil {
			return MutationPlan{}, err
		}
		plan.Steps = append(plan.Steps, links...)
		plan.Result.Linked = linked
	case resource.Notes:
		targets, err := ResolveSubjects(ctx, lookup, to)
		if err != nil {
			return MutationPlan{}, err
		}
		links, err := NoteLinkSteps(record.Str("handle"), targets)
		if err != nil {
			return MutationPlan{}, err
		}
		plan.Steps = append(plan.Steps, links...)
		plan.Result.Linked = targets
	default:
		return MutationPlan{}, fmt.Errorf("%s cannot use evidence attachment planning", options.Kind.Name)
	}
	return plan, nil
}

// planCitationDetach removes an existing citation from the named records or
// evidence lists, keeping the citation itself.
func planCitationDetach(ctx context.Context, lookup *resource.Lookup, ref string, from []string) (MutationPlan, error) {
	plan, err := PlanRecord(ctx, lookup, MutationInput{Kind: resource.Citations, Ref: ref})
	if err != nil {
		return MutationPlan{}, err
	}
	links, detached, err := citationLinkSteps(ctx, lookup, plan.Result.Record.Str("handle"), from, true)
	if err != nil {
		return MutationPlan{}, err
	}
	plan.Steps = append(plan.Steps, links...)
	plan.Result.Linked = detached
	return plan, nil
}

// CitationCreate creates a citation over the generic creation, optionally
// attached to the To subjects.
type CitationCreate struct {
	MutationInput

	To []string
}

// Validate checks the creation without contacting the server.
func (o CitationCreate) Validate() error {
	if o.Kind != resource.Citations || o.Ref != "" {
		return errors.New("citation creation requires citation mutation options without a record reference")
	}
	if len(o.To) > 0 {
		return validateCitationSubjects(o.To)
	}
	return nil
}

// CreateCitation creates the citation and its attachments, or previews them
// with DryRun.
func (runtime Runtime) CreateCitation(ctx context.Context, options CitationCreate) (MutationResult, error) {
	if err := options.Validate(); err != nil {
		return MutationResult{}, err
	}
	plan, err := PlanEvidence(ctx, resource.NewLookup(runtime.Client()), options.MutationInput, options.To)
	if err != nil {
		return MutationResult{}, err
	}
	return runtime.ApplyMutationPlan(ctx, plan, options.DryRun)
}

// CitationAttach adds the existing citation Ref to the To subjects or, with
// Detach, removes it from them, keeping the citation itself.
type CitationAttach struct {
	Ref            string
	To             []string
	Detach, DryRun bool
}

// Validate checks the subjects without contacting the server.
func (o CitationAttach) Validate() error {
	return validateCitationSubjects(o.To)
}

// AttachCitation attaches or detaches the citation, or previews it with DryRun.
func (runtime Runtime) AttachCitation(ctx context.Context, options CitationAttach) (MutationResult, error) {
	if err := options.Validate(); err != nil {
		return MutationResult{}, err
	}
	lookup := resource.NewLookup(runtime.Client())
	var plan MutationPlan
	var err error
	if options.Detach {
		plan, err = planCitationDetach(ctx, lookup, options.Ref, options.To)
	} else {
		plan, err = PlanEvidence(ctx, lookup, MutationInput{Kind: resource.Citations, Ref: options.Ref}, options.To)
	}
	if err != nil {
		return MutationResult{}, err
	}
	return runtime.ApplyMutationPlan(ctx, plan, options.DryRun)
}

// Subject is a record named on the command line as TYPE:ID, e.g. person:I0001.
type Subject struct {
	Ref    string
	Kind   resource.Type
	Record resource.Object
}

// Reference names the subject as TYPE:GRAMPS_ID with its evidence path, or as
// given when the record has no Gramps ID, so a receipt shows the record a
// handle resolved to.
func (s Subject) Reference() string {
	id := s.Record.Str("gramps_id")
	if id == "" {
		return s.Ref
	}
	reference := s.Kind.Singular + ":" + id
	if _, path, ok := strings.Cut(s.Ref, "/"); ok {
		reference += "/" + path
	}
	return reference
}

// RenderLinkedSubjects prints the subject references a receipt holds, when it holds any.
func RenderLinkedSubjects(p *output.Layout, label string, refs []string) {
	if len(refs) > 0 {
		p.Lines(label, refs)
	}
}

// SubjectReferences names each subject by its Reference, as both JSON and text print it.
func SubjectReferences(subjects []Subject) []string {
	if subjects == nil {
		return nil
	}
	refs := make([]string, len(subjects))
	for i, subject := range subjects {
		refs[i] = subject.Reference()
	}
	return refs
}

// ResolveSubjects fetches every named record before anything is written, so a
// mistyped reference changes nothing.
func ResolveSubjects(ctx context.Context, lookup *resource.Lookup, refs []string) ([]Subject, error) {
	targets := []Subject{}
	seen := map[string]bool{}
	for _, ref := range refs {
		if _, _, err := resource.EvidenceSubject(resource.Notes, ref); err != nil {
			return nil, err
		}
		t, record, err := lookup.Target(ctx, ref)
		if err != nil {
			return nil, err
		}
		key := t.Name + "/" + record.Str("handle")
		if seen[key] {
			continue
		}
		seen[key] = true
		targets = append(targets, Subject{ref, t, record})
	}
	return targets, nil
}

// NoteLinkSteps adds the note to each target's notes, skipping targets that
// already have it.
func NoteLinkSteps(handle string, targets []Subject) ([]Step, error) {
	var steps []Step
	for _, target := range targets {
		step, err := editStep(target.Kind, target.Ref, target.Record, func(after resource.Object) error {
			return resource.EditHandleList(after, "note_list", []string{handle}, nil)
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
