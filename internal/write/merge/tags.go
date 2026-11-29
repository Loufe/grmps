package merge

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/write"
)

type TagOptions struct {
	Survivor, Other string
	Expect          string
	DryRun          bool
}

// TagMove replaces the merged tag with the survivor in one record's tag_list.
type TagMove struct {
	Type   resource.Type   `json:"type"`
	Before resource.Object `json:"before"`
	After  resource.Object `json:"after"`
}

// TagPlan moves every record tagged with Other to Survivor, then deletes
// Other. The pinned API has no tag merge endpoint, so each move is a typed
// record update and the deletion is a typed tag delete.
type TagPlan struct {
	Server   string          `json:"server"`
	Tree     string          `json:"tree"`
	Survivor resource.Object `json:"survivor"`
	Other    resource.Object `json:"other"`
	Moves    []TagMove       `json:"moves"`
}

// prepareTagMerge finds tagged records through the merged tag's backlinks.
func prepareTagMerge(ctx context.Context, client *gramps.Client, survivorRef, otherRef string) (TagPlan, error) {
	plan := TagPlan{Moves: []TagMove{}}
	var err error
	if plan.Server, plan.Tree, err = endpoint.Binding(ctx, client); err != nil {
		return plan, err
	}
	tags, lookup := resource.Tags, resource.NewLookup(client)
	if plan.Survivor, err = lookup.Find(ctx, tags, survivorRef); err != nil {
		return plan, err
	}
	if plan.Other, err = lookup.Find(ctx, tags, otherRef); err != nil {
		return plan, err
	}
	survivor, other := plan.Survivor.Str("handle"), plan.Other.Str("handle")
	if survivor == other {
		return plan, fault.InvalidInput(errors.New("survivor and other are the same tag"))
	}
	incoming, err := resource.Incoming(ctx, client, tags, other)
	if err != nil {
		return plan, err
	}
	if err := lookup.BatchReferences(ctx, incoming); err != nil {
		return plan, err
	}
	for _, ref := range incoming {
		before, err := lookup.ByHandle(ctx, ref.Type, ref.Handle)
		if err != nil {
			return plan, err
		}
		list, _, err := before.ArrayField("tag_list")
		if err != nil {
			return plan, err
		}
		if !slices.Contains(list, any(other)) {
			return plan, fmt.Errorf("%s %s refers to tag %s outside its tag_list", ref.Type.Singular, ref.Handle, other)
		}
		moved := []any{}
		for _, handle := range list {
			if handle == other {
				handle = survivor
			}
			if !slices.Contains(moved, handle) {
				moved = append(moved, handle)
			}
		}
		after, err := resource.Clone(before)
		if err != nil {
			return plan, err
		}
		after["tag_list"] = moved
		if ref.Type == resource.People {
			if err := write.CheckPersonWrite(ctx, lookup, after); err != nil {
				return plan, fmt.Errorf("cannot retag person %s: %w", ref.Handle, err)
			}
		}
		plan.Moves = append(plan.Moves, TagMove{Type: ref.Type, Before: before, After: after})
	}
	return plan, nil
}

func (plan TagPlan) ReviewHash() (string, error) { return planmodel.Hash(plan) }

func (plan TagPlan) StepLabels() []write.StepLabel {
	labels := []write.StepLabel{}
	for _, move := range plan.Moves {
		labels = append(labels, write.StepLabel{Action: "update", RecordRef: resource.RefOf(move.Type, move.Before)})
	}
	return append(labels, write.StepLabel{Action: "delete", RecordRef: resource.RefOf(resource.Tags, plan.Other)})
}

// TagMergePreview lists the records a tag merge retags, each marked when it already carries the surviving tag.
type TagMergePreview struct {
	write.PreviewHead
	Action   string    `json:"action"`
	Type     string    `json:"type"`
	Survivor MergedTag `json:"survivor"`
	Other    MergedTag `json:"other"`
	resource.Listing[TaggedRecord]
	CanApply bool `json:"can_apply"`
}

func (v TagMergePreview) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line("Merge tags")
	p.Fields(output.Field("Survivor", v.Survivor.Name), output.Field("Merge into survivor", v.Other.Name),
		output.Field("Can apply", v.CanApply))
	v.Listing.RenderText(p, "Records to retag", "", []string{"Type", "ID", "Already tagged"}, func(record TaggedRecord) []string {
		return []string{record.Type, record.GrampsID, strconv.FormatBool(record.AlreadyTagged)}
	})
	v.PreviewHead.RenderText(p)
	return p.Err()
}

// MergedTag names a tag in a tag merge.
type MergedTag struct {
	resource.RecordRef
	Name string `json:"name"`
}

// TaggedRecord is a record the merge retags.
type TaggedRecord struct {
	resource.RecordRef
	AlreadyTagged bool `json:"already_tagged"`
}

func (plan TagPlan) Preview(hash string) output.Text {
	records := []TaggedRecord{}
	for _, move := range plan.Moves {
		before, _ := move.Before["tag_list"].([]any)
		records = append(records, TaggedRecord{RecordRef: resource.RefOf(move.Type, move.Before), AlreadyTagged: slices.Contains(before, plan.Survivor["handle"])})
	}
	tag := func(record resource.Object) MergedTag {
		return MergedTag{RecordRef: resource.RefOf(resource.Tags, record), Name: record.Str("name")}
	}
	return TagMergePreview{PreviewHead: write.PreviewHead{DryRun: true, ReviewHash: hash}, Action: "merge", Type: resource.Tags.Singular, Survivor: tag(plan.Survivor), Other: tag(plan.Other), Listing: resource.CompleteListing(records), CanApply: true}
}

// Tags deletes the merged tag last, only after every move is verified and its
// backlinks are empty.
func Tags(ctx context.Context, runtime write.Runtime, options TagOptions) (write.Result, error) {
	return write.Reviewed[TagPlan]{
		Prepare: func(ctx context.Context, client *gramps.Client) (TagPlan, error) {
			return prepareTagMerge(ctx, client, options.Survivor, options.Other)
		},
		Stale:    "tagged records changed since review; no record updated",
		Dispatch: mergeTags,
	}.Run(ctx, runtime, write.Review{Expect: options.Expect, DryRun: options.DryRun, Required: true})
}

func mergeTags(ctx context.Context, session *write.Session, plan TagPlan) (write.Result, error) {
	steps := make([]write.Step, len(plan.Moves))
	for i, move := range plan.Moves {
		steps[i] = write.Step{Type: move.Type, Before: move.Before, After: move.After}
	}
	return session.RunPlanBatch(ctx, plan.StepLabels(), steps, func(ctx context.Context, _ int, change write.Change) (write.Result, error) {
		return session.DeleteRecord(ctx, change, resource.Tags, plan.Other)
	})
}
