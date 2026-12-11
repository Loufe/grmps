package write

import (
	"context"
	"errors"
	"slices"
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

// Prepare validates the creation and returns the write without contacting the server.
func (o NoteCreate) Prepare() (func(context.Context, Runtime) (MutationResult, error), error) {
	notes := resource.Notes
	fields, err := resource.Clone(o.Fields)
	if err != nil {
		return nil, err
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
		return nil, err
	}
	styled := patch.Obj("text")
	if strings.TrimSpace(styled.Str("string")) == "" {
		return nil, errors.New("note text is empty; supply --text, --input or --set text.string=TEXT")
	}
	if err := resource.AppendTextStyles(styled, o.Styles); err != nil {
		return nil, err
	}
	if styled["tags"] == nil {
		styled["tags"] = []any{}
	}
	patch, err = resource.Clone(patch)
	if err != nil {
		return nil, err
	}
	mutation := o.MutationInput
	mutation.Kind, mutation.Input, mutation.Fields, mutation.Sets = notes, patch, nil, nil
	for _, subject := range o.To {
		if _, _, err := resource.EvidenceSubject(notes, subject); err != nil {
			return nil, err
		}
	}
	if _, err := mutation.Patch(); err != nil {
		return nil, err
	}
	to := slices.Clone(o.To)
	return func(ctx context.Context, runtime Runtime) (MutationResult, error) {
		plan, err := PlanEvidence(ctx, resource.NewLookup(runtime.Client()), mutation, to)
		if err != nil {
			return MutationResult{}, err
		}
		return runtime.ApplyMutationPlan(ctx, plan, mutation.DryRun)
	}, nil
}

// NoteEdit changes a note's text, type or format over a generic edit. Styles
// are appended against the stored text after the patch.
type NoteEdit struct {
	MutationInput

	Text, Type   *string
	Preformatted *bool
	Styles       []string
}

// Prepare validates the edit and returns the write without contacting the server.
func (o NoteEdit) Prepare() (func(context.Context, Runtime) (MutationResult, error), error) {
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
		return nil, fault.InvalidInput(errors.New("supply --text, --type, --style, --input, --set or a list edit"))
	}
	patch := resource.Object{}
	if mutation.HasChanges() {
		var err error
		if patch, err = mutation.Patch(); err != nil {
			return nil, err
		}
	}
	for _, assignment := range o.Styles {
		if err := resource.ValidateTextStyle(assignment); err != nil {
			return nil, err
		}
	}
	styles := slices.Clone(o.Styles)
	prepare := func(ctx context.Context, lookup *resource.Lookup, before resource.Object) (resource.Object, error) {
		owned, err := resource.Clone(patch)
		if err != nil {
			return nil, err
		}
		after, err := PrepareGenericMutation(ctx, lookup, mutation, before, owned)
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
		if err := resource.AppendTextStyles(styled, styles); err != nil {
			return nil, err
		}
		return after, nil
	}
	return func(ctx context.Context, runtime Runtime) (MutationResult, error) {
		return runtime.MutatePrepared(ctx, mutation, prepare)
	}, nil
}
