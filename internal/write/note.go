package write

import (
	"context"
	"errors"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/resource"
)

// NoteCreate creates a note over the Input patch, optionally attached to the
// To subjects. Styles are appended to the text's tags.
type NoteCreate struct {
	MutationInput

	To, Styles   []string
	Text, Type   *string
	Preformatted *bool
}

// Mutation returns the validated creation, without contacting the server.
func (o NoteCreate) Mutation() (MutationInput, error) {
	notes := resource.Notes
	fields, err := resource.Clone(o.Fields)
	if err != nil {
		return MutationInput{}, err
	}
	if fields == nil {
		fields = resource.Object{}
	}
	if o.Type != nil {
		fields["type"] = *o.Type
	} else if o.Input["type"] == nil && fields["type"] == nil {
		fields["type"] = "Research"
	}
	if o.Text != nil {
		styled := fields.Obj("text")
		if styled == nil {
			styled = resource.Object{}
			fields["text"] = map[string]any(styled)
		}
		styled["string"] = *o.Text
	}
	if o.Preformatted != nil {
		fields["format"] = resource.NoteFormat(*o.Preformatted)
	}
	patch, err := resource.MutationPatch(notes, o.Input, fields, o.Sets)
	if err != nil {
		return MutationInput{}, err
	}
	styled := patch.Obj("text")
	if strings.TrimSpace(styled.Str("string")) == "" {
		return MutationInput{}, errors.New("note text is empty; supply --text, --input or --set text.string=TEXT")
	}
	if err := resource.AppendTextStyles(styled, o.Styles); err != nil {
		return MutationInput{}, err
	}
	if styled["tags"] == nil {
		styled["tags"] = []any{}
	}
	patch, err = resource.Clone(patch)
	if err != nil {
		return MutationInput{}, err
	}
	mutation := o.MutationInput
	mutation.Kind, mutation.Input, mutation.Fields, mutation.Sets = notes, patch, nil, nil
	for _, subject := range o.To {
		if _, _, err := resource.EvidenceSubject(notes, subject); err != nil {
			return mutation, err
		}
	}
	_, err = mutation.Patch()
	return mutation, err
}

// CreateNote creates the note and its attachments, or previews them with DryRun.
func (runtime Runtime) CreateNote(ctx context.Context, options NoteCreate) (MutationResult, error) {
	mutation, err := options.Mutation()
	if err != nil {
		return MutationResult{}, err
	}
	plan, err := PlanEvidence(ctx, resource.NewLookup(runtime.Client()), mutation, options.To)
	if err != nil {
		return MutationResult{}, err
	}
	return runtime.ApplyMutationPlan(ctx, plan, mutation.DryRun)
}

// NoteEdit changes a note's text, type or format over a generic edit. Styles
// are appended against the stored text after the patch.
type NoteEdit struct {
	MutationInput

	Text, Type   *string
	Preformatted *bool
	Styles       []string
}

// prepared returns the generic edit and its patch, without contacting the server.
func (o NoteEdit) prepared() (MutationInput, resource.Object, error) {
	mutation := o.MutationInput
	mutation.Kind = resource.Notes
	mutation.Fields = resource.Object{}
	if o.Text != nil {
		mutation.Fields["text"] = map[string]any{"string": *o.Text}
	}
	if o.Type != nil {
		mutation.Fields["type"] = *o.Type
	}
	if o.Preformatted != nil {
		mutation.Fields["format"] = resource.NoteFormat(*o.Preformatted)
	}
	if !mutation.HasChanges() && len(o.Styles) == 0 {
		return mutation, nil, fault.InvalidInput(errors.New("supply --text, --type, --style, --input, --set or a list edit"))
	}
	patch := resource.Object{}
	if mutation.HasChanges() {
		var err error
		if patch, err = mutation.Patch(); err != nil {
			return mutation, nil, err
		}
	}
	for _, assignment := range o.Styles {
		if err := resource.ValidateTextStyle(assignment); err != nil {
			return mutation, nil, err
		}
	}
	return mutation, patch, nil
}

// Validate checks the edit without contacting the server.
func (o NoteEdit) Validate() error {
	_, _, err := o.prepared()
	return err
}

// EditNote applies the edit to the stored note, or previews it with DryRun.
func (runtime Runtime) EditNote(ctx context.Context, options NoteEdit) (MutationResult, error) {
	mutation, patch, err := options.prepared()
	if err != nil {
		return MutationResult{}, err
	}
	return runtime.MutatePrepared(ctx, mutation, func(ctx context.Context, lookup *resource.Lookup, before resource.Object) (resource.Object, error) {
		after, err := PrepareGenericMutation(ctx, lookup, mutation, before, patch)
		if err != nil {
			return nil, err
		}
		styled, found, err := after.ObjectField("text")
		if err != nil {
			return nil, err
		}
		if !found {
			return nil, errors.New("note has no styled text")
		}
		if err := resource.AppendTextStyles(styled, options.Styles); err != nil {
			return nil, err
		}
		return after, nil
	})
}
