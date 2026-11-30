package write

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
)

type NoteNormalizeOptions struct {
	Refs               []string
	DecodeEntities     bool
	RetypeFrom, Retype string
	Expect             string
	DryRun             bool
}

func (options NoteNormalizeOptions) Validate() error {
	if !options.DecodeEntities && options.RetypeFrom == "" {
		return fault.InvalidInput(errors.New("choose --decode-entities and/or --retype FROM=TO"))
	}
	if options.RetypeFrom != "" && (strings.TrimSpace(options.Retype) == "" || options.Retype == options.RetypeFrom) {
		return fault.InvalidInput(errors.New("--retype needs different nonempty FROM=TO types"))
	}
	if len(options.Refs) == 0 {
		return fault.InvalidInput(errors.New("select at least one note"))
	}
	return nil
}

// NoteNormalization is one reviewed note change. Fragments show each decoded
// entity with surrounding text.
type NoteNormalization struct {
	Before    resource.Object `json:"before"`
	After     resource.Object `json:"after"`
	Fragments []NoteFragment  `json:"fragments"`
}

// NoteFragment is one decoded entity and the text around it before decoding.
type NoteFragment struct {
	Entity  string `json:"entity"`
	Decoded string `json:"decoded"`
	Before  string `json:"before"`
}

// NoteSkip is a selected note left alone and why.
type NoteSkip struct {
	resource.RecordRef
	Reason string `json:"reason"`
}

// NoteNormalizePlan binds reviewed lossless note normalizations to one server
// and tree. Notes left unchanged or skipped remain part of the reviewed
// selection, so the hash covers the decision to leave them alone.
type NoteNormalizePlan struct {
	Server         string              `json:"server"`
	Tree           string              `json:"tree"`
	Selection      []string            `json:"selection"`
	DecodeEntities bool                `json:"decode_entities"`
	RetypeFrom     string              `json:"retype_from,omitempty"`
	RetypeTo       string              `json:"retype_to,omitempty"`
	Changes        []NoteNormalization `json:"changes"`
	Unchanged      []string            `json:"unchanged"`
	Skipped        []NoteSkip          `json:"skipped"`
}

// decodeNoteEntities decodes each terminated HTML entity once, matching the
// note-html-entities audit, and moves every style range boundary by the text
// removed before it. Malformed styles, or a boundary strictly inside an entity
// with no unambiguous new position, refuse the note.
func decodeNoteEntities(text resource.Object) (resource.Object, []NoteFragment, error) {
	source := text.Str("string")
	runes := []rune(source)
	type replacement struct {
		start, end int
		with       []rune
	}
	replacements := []replacement{}
	// Entity offsets are bytes; convert them to Unicode character offsets.
	byteToRune := make([]int, len(source)+1)
	r := 0
	for i := range source {
		byteToRune[i] = r
		r++
	}
	byteToRune[len(source)] = r
	for _, entity := range resource.HTMLEntities(source) {
		replacements = append(replacements, replacement{byteToRune[entity.Start], byteToRune[entity.End], []rune(entity.Decoded)})
	}
	if len(replacements) == 0 {
		return text, nil, nil
	}
	if err := resource.ValidateStyledText(text); err != nil {
		return nil, nil, err
	}
	moved := func(offset int) (int, error) {
		shift := 0
		for _, item := range replacements {
			if offset > item.start && offset < item.end {
				return 0, fmt.Errorf("a style boundary at %d falls inside entity %s", offset, string(runes[item.start:item.end]))
			}
			if item.end <= offset {
				shift += item.end - item.start - len(item.with)
			}
		}
		return offset - shift, nil
	}
	after, err := resource.Clone(text)
	if err != nil {
		return nil, nil, err
	}
	for _, tag := range resource.List(after["tags"]) {
		ranges, _ := tag["ranges"].([]any)
		for _, value := range ranges {
			pair, _ := value.([]any)
			for i, bound := range pair {
				number, _ := bound.(json.Number)
				offset, err := number.Int64()
				if err != nil {
					return nil, nil, errors.New("note style has a malformed range offset")
				}
				next, err := moved(int(offset))
				if err != nil {
					return nil, nil, err
				}
				pair[i] = json.Number(strconv.Itoa(next))
			}
		}
	}
	output, fragments, last := []rune{}, []NoteFragment{}, 0
	for _, item := range replacements {
		output = append(append(output, runes[last:item.start]...), item.with...)
		last = item.end
		from, to := max(0, item.start-24), min(len(runes), item.end+24)
		fragments = append(fragments, NoteFragment{Entity: string(runes[item.start:item.end]), Decoded: string(item.with), Before: string(runes[from:to])})
	}
	after["string"] = string(append(output, runes[last:]...))
	return after, fragments, nil
}

// prepareNoteNormalization reads the selected notes and plans the requested
// normalizations. Notes needing no change stay unchanged; notes whose styles
// cannot be adjusted unambiguously are skipped with a reason.
func prepareNoteNormalization(ctx context.Context, client *gramps.Client, options NoteNormalizeOptions) (NoteNormalizePlan, error) {
	if err := options.Validate(); err != nil {
		return NoteNormalizePlan{}, err
	}
	kind := resource.Notes
	lookup := resource.NewLookup(client)
	handles, err := lookup.Handles(ctx, kind, options.Refs)
	if err != nil {
		return NoteNormalizePlan{}, err
	}
	if len(handles) != len(options.Refs) {
		return NoteNormalizePlan{}, fault.InvalidInput(errors.New("a note is selected more than once"))
	}
	return prepareNoteSelection(ctx, client, lookup, handles, options.DecodeEntities, options.RetypeFrom, options.Retype)
}

func prepareNoteSelection(ctx context.Context, client *gramps.Client, lookup *resource.Lookup, handles []string, decode bool, from, to string) (NoteNormalizePlan, error) {
	plan := NoteNormalizePlan{Selection: handles, DecodeEntities: decode, RetypeFrom: from, RetypeTo: to, Changes: []NoteNormalization{}, Unchanged: []string{}, Skipped: []NoteSkip{}}
	var err error
	if plan.Server, plan.Tree, err = endpoint.Binding(ctx, client); err != nil {
		return plan, err
	}
	kind := resource.Notes
	if err := lookup.Batch(ctx, kind, handles); err != nil {
		return plan, err
	}
	for _, handle := range handles {
		before, err := lookup.ByHandle(ctx, kind, handle)
		if err != nil {
			return plan, err
		}
		after, err := resource.Clone(before)
		if err != nil {
			return plan, err
		}
		change := NoteNormalization{Before: before, After: after, Fragments: []NoteFragment{}}
		if decode {
			text, fragments, err := decodeNoteEntities(before.Obj("text"))
			if err != nil {
				plan.Skipped = append(plan.Skipped, NoteSkip{RecordRef: resource.RefOf(kind, before), Reason: err.Error()})
				continue
			}
			if len(fragments) > 0 {
				after["text"], change.Fragments = map[string]any(text), fragments
			}
		}
		if from != "" && before.Str("type") == from {
			after["type"] = to
		}
		if len(resource.Changes(before, after)) == 0 {
			plan.Unchanged = append(plan.Unchanged, before.Str("gramps_id"))
			continue
		}
		plan.Changes = append(plan.Changes, change)
	}
	return plan, nil
}

func (plan NoteNormalizePlan) ReviewHash() (string, error) { return planmodel.Hash(plan) }

func (plan NoteNormalizePlan) StepLabels() []StepLabel {
	labels := []StepLabel{}
	for _, change := range plan.Changes {
		labels = append(labels, StepLabel{Action: "update", RecordRef: resource.RefOf(resource.Notes, change.Before)})
	}
	return labels
}

// NotePreview lists the reviewed note normalizations and the selected notes left alone.
type NotePreview struct {
	PreviewHead
	Action    string       `json:"action"`
	Type      string       `json:"type"`
	Changes   []NoteChange `json:"changes"`
	Count     int          `json:"count"`
	Unchanged []string     `json:"unchanged"`
	Skipped   []NoteSkip   `json:"skipped"`
	CanApply  bool         `json:"can_apply"`
}

func (v NotePreview) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line("Normalize notes")
	p.Fields(output.Field("Can apply", v.CanApply), output.Field("Unchanged", len(v.Unchanged)))
	p.Section("Changes", len(v.Changes), func(p *output.Layout) {
		for _, change := range v.Changes {
			p.Line(change.TextLabel(), strings.Join(change.Changed, ", "))
			p.Indent(func(p *output.Layout) {
				if change.Retype != nil {
					p.Linef("Type: %v → %v", change.Retype.From, change.Retype.To)
				}
				for _, fragment := range change.Fragments {
					p.Linef("%s → %q", fragment.Entity, fragment.Decoded)
				}
			})
		}
	})
	if len(v.Skipped) > 0 {
		p.Section("Skipped", len(v.Skipped), func(p *output.Layout) {
			for _, skip := range v.Skipped {
				p.Line(skip.TextLabel(), skip.Reason)
			}
		})
	}
	v.RenderText(p)
	return p.Err()
}

// NoteChange is one note's reviewed normalization: the fields it changes, each decoded entity and any type change.
type NoteChange struct {
	resource.RecordRef
	Changed   []string       `json:"changed"`
	Fragments []NoteFragment `json:"fragments"`
	Retype    *TypeChange    `json:"retype,omitempty"`
}

// TypeChange is a record's type before and after a write.
type TypeChange struct {
	From any `json:"from"`
	To   any `json:"to"`
}

func (plan NoteNormalizePlan) Preview(hash string) output.Text {
	changes := []NoteChange{}
	for _, change := range plan.Changes {
		entry := NoteChange{RecordRef: resource.RefOf(resource.Notes, change.Before), Changed: []string{}, Fragments: change.Fragments}
		for _, item := range resource.Changes(change.Before, change.After) {
			entry.Changed = append(entry.Changed, item.Str("field"))
		}
		if change.Before.Str("type") != change.After.Str("type") {
			entry.Retype = &TypeChange{From: change.Before["type"], To: change.After["type"]}
		}
		changes = append(changes, entry)
	}
	return NotePreview{PreviewHead: PreviewHead{DryRun: true, ReviewHash: hash}, Action: "normalize", Type: "note", Changes: changes, Count: len(changes), Unchanged: plan.Unchanged, Skipped: plan.Skipped, CanApply: len(plan.Changes) > 0}
}

func (runtime Runtime) NormalizeNotes(ctx context.Context, options NoteNormalizeOptions) (Result, error) {
	return Reviewed[NoteNormalizePlan]{
		Prepare: func(ctx context.Context, client *gramps.Client) (NoteNormalizePlan, error) {
			return prepareNoteNormalization(ctx, client, options)
		},
		Stale:    "selected notes changed since review; no note updated",
		Dispatch: normalizeNotes,
	}.Run(ctx, runtime, Review{Expect: options.Expect, DryRun: options.DryRun, Required: true})
}

func normalizeNotes(ctx context.Context, session *Session, plan NoteNormalizePlan) (Result, error) {
	if len(plan.Changes) == 0 {
		return Result{}, fault.InvalidInput(errors.New("no selected note needs normalization"))
	}
	kind := resource.Notes
	steps := make([]Step, len(plan.Changes))
	for i, change := range plan.Changes {
		steps[i] = Step{Type: kind, Before: change.Before, After: change.After, Ref: "note:" + change.Before.Str("gramps_id")}
	}
	return session.RunPlanBatch(ctx, plan.StepLabels(), steps, nil)
}
