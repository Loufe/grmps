// Package merge merges Gramps records through reviewed plans: single merges
// with field and vital-event selection, batched duplicate merges with an
// injected audit identity, and tag merges. A merge is never retried and is
// verified against the survivor and redirected backlinks.
package merge

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
)

// mergeWrite reviews merging other into survivor with the accepted discards.
func mergeWrite(kind resource.Type, survivor, other string, accepted []string) write.Reviewed[mergeReview] {
	return write.Reviewed[mergeReview]{
		Prepare: func(ctx context.Context, client *gramps.Client) (mergeReview, error) {
			plan, err := Prepare(ctx, client, kind, survivor, other)
			if err != nil {
				return mergeReview{MergePlan: plan}, err
			}
			labels, err := mergeLabels(ctx, client, plan)
			hash, hashErr := plan.ReviewHash()
			return mergeReview{plan, accepted, labels, hash}, errors.Join(err, hashErr)
		},
		Stale: "merge candidates, backlinks or related records changed since review; no merge sent",
		Dispatch: func(ctx context.Context, session *write.Session, review mergeReview) (write.Result, error) {
			if err := review.ValidateDiscard(review.accepted); err != nil {
				return write.Result{}, err
			}
			change, err := session.Declare(review.RecordChanges())
			if err != nil {
				return write.Result{}, err
			}
			return sendReviewed(ctx, session, change, review.MergePlan, review.hash)
		},
	}
}

// Recover verifies a merge whose dispatch may have committed, exactly as
// a confirmed response would be verified. It never dispatches the merge again.
func Recover(ctx context.Context, client *gramps.Client, plan planmodel.MergePlan) (write.Result, error) {
	hash, err := plan.ReviewHash()
	if err != nil {
		return write.Result{}, err
	}
	return (&mergeVerification{plan: plan, hash: hash}).verify(ctx, client)
}

// SendSaved dispatches a fresh reconciliation intent after its caller saves it
// under the write lock, counted by change. A previously pending merge must use
// Recover.
func SendSaved(ctx context.Context, session *write.Session, change write.Change, saved planmodel.SavedMerge) (write.Result, error) {
	if saved.Pending == nil {
		return write.Result{}, errors.New("missing merge intent; no merge sent")
	}
	want, err := saved.Pending.ReviewHash()
	if err != nil {
		return write.Result{}, err
	}
	// The native endpoint has no conditional form (api/resources/merge.py:111-135,
	// 143-172, 187-208). Repeat the full review after the local checkpoint.
	current, err := PrepareSaved(ctx, session.Client(), saved)
	if err != nil {
		return write.Result{}, fmt.Errorf("recheck saved merge; no merge sent: %w", err)
	}
	hash, err := current.ReviewHash()
	if err != nil {
		return write.Result{}, err
	}
	if hash != want {
		return write.Result{}, fault.StaleReview(errors.New("merge candidates, backlinks or related records changed since saving the review; no merge sent"))
	}
	return sendReviewed(ctx, session, change, current, hash)
}

// sendReviewed sends a checked merge once and verifies the stored state. hash
// is the plan's review hash.
func sendReviewed(ctx context.Context, session *write.Session, change write.Change, plan planmodel.MergePlan, hash string) (write.Result, error) {
	verification := &mergeVerification{plan: plan, hash: hash}
	body, err := resource.Encode(plan.Arguments)
	if err != nil {
		return write.Result{}, err
	}
	if err := ctx.Err(); err != nil {
		return write.Result{}, err
	}
	kind, survivor, other := plan.Type, plan.Survivor.Str("handle"), plan.Other.Str("handle")
	if _, err := session.Send(ctx, change, gramps.Request{Method: "POST", Path: kind.Name + "/" + url.PathEscape(survivor) + "/merge/" + url.PathEscape(other), Body: body}); err != nil {
		if write.MayHaveCommitted(err) {
			return verification.fail(fmt.Errorf("merge may have committed: %w", err))
		}
		rejected := write.Rejected(err)
		return write.Result{Outcome: rejected.Result}, rejected
	}
	ctx, cancel := write.VerificationContext(ctx)
	defer cancel()
	return verification.verify(ctx, session.Client())
}

type Options struct {
	Kind                    resource.Type
	Survivor, Other, Expect string
	Accepted                []string
	DryRun                  bool
}

// mergeReview previews a merge with the discards the user has accepted and
// the labels of records the preview names by handle; its hash, computed once
// when prepared, covers only the plan.
type mergeReview struct {
	planmodel.MergePlan
	accepted []string
	labels   map[resource.Reference]string
	hash     string
}

func (review mergeReview) ReviewHash() (string, error) { return review.hash, nil }

// MergePreview reviews merging other into survivor: the other records the merge commits and their references it moves, what the removed record brings to the survivor, the survivor's values it replaces with the other's, as change entries, the values it loses, the birth and death selections, the selection indexes it shifts, whether the home person moves to the survivor, which history undo does not reverse, what blocks it and the native merge arguments. Media is the survivor's reviewed original, null for other record types.
type MergePreview struct {
	write.PreviewHead
	Action          string                      `json:"action"`
	Type            string                      `json:"type"`
	Survivor        resource.TitledRef          `json:"survivor"`
	Other           resource.TitledRef          `json:"other"`
	Incoming        []MergeRecord               `json:"incoming"`
	Carried         MergeCarried                `json:"carried"`
	Changed         []resource.Object           `json:"changed"`
	Discarded       []MergeDiscard              `json:"discarded"`
	VitalSelections []planmodel.MergeVital      `json:"vital_selections"`
	VitalShifts     []planmodel.MergeVitalShift `json:"vital_shifts"`
	HomePerson      bool                        `json:"home_person"`
	Blockers        []string                    `json:"blockers"`
	Arguments       resource.Object             `json:"arguments"`
	Media           any                         `json:"media"`
	RecordChanges   int                         `json:"record_changes"`
	CanApply        bool                        `json:"can_apply"`
}

func (v MergePreview) RenderText(p *output.Layout) {
	p.Line("Merge", v.Type)
	p.Fields(output.Field("Survivor", mergeLabel(v.Survivor)), output.Field("Merge into survivor", mergeLabel(v.Other)),
		output.Field("Record changes", v.RecordChanges), output.Field("Can apply", v.CanApply))
	v.renderEffects(p)
	renderMergeDetails(p, "", v.Blockers, v.VitalSelections)
	if len(v.Incoming) > 0 {
		p.Section("Incoming references", len(v.Incoming), func(p *output.Layout) {
			for _, incoming := range v.Incoming {
				p.Line(incoming.Type, cmp.Or(incoming.GrampsID, incoming.Handle), incoming.FieldLabels(incoming.Paths...))
			}
		})
	}
	v.PreviewHead.RenderText(p)
}

func mergeLabel(ref resource.TitledRef) string {
	return strings.TrimSpace(cmp.Or(ref.GrampsID, ref.Handle) + " " + ref.Title)
}

func (v MergePreview) renderEffects(p *output.Layout) {
	if len(v.Changed) > 0 {
		p.Line("Changed survivor fields:")
		p.Indent(func(p *output.Layout) { p.Document(planmodel.RecordDiff{Changes: v.Changed}) })
	}
	survivor := resource.RecordRef{Type: v.Type}
	v.Carried.renderText(p, survivor)
	if len(v.Discarded) > 0 {
		p.Section("Discarded fields", len(v.Discarded), func(p *output.Layout) {
			for _, field := range v.Discarded {
				p.Line(survivor.FieldLabels(field.Field), fmt.Sprintf("kept %v, lost %v", discardValue(field.KeptID, field.Kept), discardValue(field.LostID, field.Lost)))
			}
		})
	}
	if len(v.VitalShifts) > 0 {
		p.Section("Vital selection shifts", len(v.VitalShifts), func(p *output.Layout) {
			for _, shift := range v.VitalShifts {
				p.Line(shift.TextLabel(), shift.FieldLabels(shift.Field), fmt.Sprintf("%d → %d", shift.From, shift.To))
			}
		})
	}
	if v.HomePerson {
		p.Line("The home person moves to the survivor. History undo leaves that setting in place.")
	}
}

func discardValue(id string, value any) any {
	if id != "" {
		return id
	}
	return value
}

// renderMergeDetails shows the labels of the discarded fields, the blockers
// and the vital selections.
func renderMergeDetails(p *output.Layout, discarded string, blockers []string, vitals []planmodel.MergeVital) {
	p.Fields(output.Field("Discarded fields", discarded))
	if len(blockers) > 0 {
		p.Section("Blockers", len(blockers), func(p *output.Layout) {
			for _, blocker := range blockers {
				p.Line(blocker)
			}
		})
	}
	if len(vitals) > 0 {
		p.Section("Vital selections", len(vitals), func(p *output.Layout) {
			for _, vital := range vitals {
				field, _, _ := strings.Cut(vital.Field, "_")
				p.Line(field+":", vital.ChosenFrom)
			}
		})
	}
}

func (review mergeReview) Preview(hash string) output.Text {
	plan := review.MergePlan
	label := func(ref resource.Reference) string { return review.labels[ref] }
	return MergePreview{PreviewHead: write.PreviewHead{DryRun: true, ReviewHash: hash}, Action: "merge_review", Type: plan.Type.Singular, Survivor: resource.TitledRefOf(plan.Type, plan.Survivor), Other: resource.TitledRefOf(plan.Type, plan.Other), Incoming: mergeRecords(plan), Carried: mergeCarried(plan, label), Changed: mergeChanges(plan), Discarded: mergeDiscards(plan, label), VitalSelections: plan.Vitals, VitalShifts: plan.VitalShifts, HomePerson: plan.HomePerson, Blockers: plan.Blockers, Arguments: plan.Arguments, Media: plan.Media, RecordChanges: plan.RecordChanges(), CanApply: plan.ValidateDiscard(review.accepted) == nil}
}

// Run returns the verified survivor as the result's Record.
func Run(ctx context.Context, runtime write.Runtime, options Options) (write.Result, error) {
	return mergeWrite(options.Kind, options.Survivor, options.Other, options.Accepted).Run(ctx, runtime, write.Review{Expect: options.Expect, DryRun: options.DryRun, Required: true})
}
