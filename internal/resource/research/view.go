package research

import (
	"context"
	"errors"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
)

// View renders one record's research view after WarmSelection batched its reads.
func View(ctx context.Context, lookup *Reader, kind resource.Type, record resource.Object) (output.Text, error) {
	switch kind {
	case resource.People:
		return document(PersonDetails(ctx, lookup, record))
	case resource.Sources:
		return document(SourceDetails(ctx, lookup, record))
	case resource.Repositories:
		return RepositorySummary(record), nil
	case resource.Notes:
		return NoteView{Handle: record["handle"], GrampsID: record["gramps_id"], Type: record["type"], Text: record.Obj("text").Str("string"), Format: record["format"], Private: record["private"], Tags: record["tag_list"]}, nil
	case resource.Tags:
		return TagView{Handle: record["handle"], Name: record["name"], Color: record["color"], Priority: record["priority"]}, nil
	}
	if HasView(kind) {
		return document(Details(ctx, lookup, kind, record))
	}
	return kind.Summary().Of(record), nil
}

// NoteView is a note's identity, type, whole text, format, privacy and tags.
type NoteView struct {
	Handle   any    `json:"handle"`
	GrampsID any    `json:"gramps_id"`
	Type     any    `json:"type"`
	Text     string `json:"text"`
	Format   any    `json:"format"`
	Private  any    `json:"private"`
	Tags     any    `json:"tag_list"`
}

// TagView is a tag's handle, name, color and priority.
type TagView struct {
	Handle   any `json:"handle"`
	Name     any `json:"name"`
	Color    any `json:"color"`
	Priority any `json:"priority"`
}

// document returns a view as a document, or nil when it failed.
func document[T output.Text](view T, err error) (output.Text, error) {
	if err != nil {
		return nil, err
	}
	return view, nil
}

// Selection reads stored records or expands their selected research views in reference order.
type Selection struct {
	Kind              resource.Type
	Refs              []string
	View              Options
	Expand, Backlinks bool
}

func (s Selection) Validate() error {
	if len(s.Refs) == 0 {
		return fault.InvalidInput(errors.New("supply at least one record reference"))
	}
	if s.Expand {
		return fault.InvalidInput(Validate(s.Kind, s.View))
	}
	return fault.InvalidInput(s.View.Validate())
}

// Read visits each stored record, or its research view with Expand, in reference order.
func (s Selection) Read(ctx context.Context, lookup *resource.Lookup, visit func(output.Text) error) error {
	if s.Backlinks {
		if err := lookup.IncludeBacklinks(); err != nil {
			return err
		}
	}
	reader, err := NewReader(lookup, s.View)
	if err != nil {
		return err
	}
	if s.Expand {
		roots, err := lookup.ResolveRecords(ctx, s.Kind, s.Refs)
		if err != nil {
			return err
		}
		if err := reader.WarmSelection(ctx, s.Kind, roots); err != nil {
			return err
		}
	} else if err := lookup.Resolve(ctx, s.Kind, s.Refs); err != nil {
		return err
	}
	for _, ref := range s.Refs {
		record, err := lookup.Find(ctx, s.Kind, ref)
		if err != nil {
			return err
		}
		var value output.Text = record
		if s.Expand {
			if value, err = View(ctx, reader, s.Kind, record); err != nil {
				return err
			}
		}
		if err := visit(value); err != nil {
			return err
		}
	}
	return nil
}
