// Package merge merges Gramps records through reviewed plans: single merges
// with field and vital-event selection, batched duplicate merges with an
// injected audit identity, and tag merges. A merge is never retried and is
// verified against the survivor and redirected backlinks.
package merge

import (
	"context"
	"errors"
	"fmt"
	"net/url"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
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
			ids, err := referenceIDs(ctx, client, resource.Changes(plan.Survivor, plan.Other))
			hash, hashErr := plan.ReviewHash()
			return mergeReview{plan, accepted, ids, hash}, errors.Join(err, hashErr)
		},
		Stale: "merge candidates, backlinks or related records changed since review; no merge sent",
		Dispatch: func(ctx context.Context, session *write.Session, review mergeReview) (write.Result, error) {
			if err := review.ValidateDiscard(review.accepted); err != nil {
				return write.Result{}, err
			}
			change, err := session.Declare(planmodel.MergeRecordChanges(review.MergePlan))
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
	// The native endpoint has no conditional form (api/resources/merge.py:114-137,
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
// the Gramps IDs of records its differences refer to; its hash, computed once
// when prepared, covers only the plan.
type mergeReview struct {
	planmodel.MergePlan
	accepted []string
	ids      map[string]string
	hash     string
}

func (review mergeReview) ReviewHash() (string, error) { return review.hash, nil }

// MergePreview reviews merging other into survivor: both records, how they differ, the records whose references move, what the merge discards or blocks it, and the native merge arguments. Media is the survivor's reviewed original, null for other record types.
type MergePreview struct {
	write.PreviewHead
	Action          string                    `json:"action"`
	Type            string                    `json:"type"`
	Survivor        resource.Object           `json:"survivor"`
	Other           resource.Object           `json:"other"`
	Differences     []resource.Object         `json:"differences"`
	Incoming        []planmodel.MergeIncoming `json:"incoming"`
	DiscardedFields []string                  `json:"discarded_fields"`
	Blockers        []string                  `json:"blockers"`
	Arguments       resource.Object           `json:"arguments"`
	Media           any                       `json:"media"`
	VitalSelections []planmodel.MergeVital    `json:"vital_selections"`
	RecordChanges   int                       `json:"record_changes"`
	CanApply        bool                      `json:"can_apply"`
}

func (review mergeReview) Preview(hash string) any {
	plan := review.MergePlan
	return MergePreview{PreviewHead: write.PreviewHead{DryRun: true, ReviewHash: hash}, Action: "merge_review", Type: plan.Type.Singular, Survivor: plan.Survivor, Other: plan.Other, Differences: withReferenceIDs(resource.Changes(plan.Survivor, plan.Other), review.ids), Incoming: plan.Incoming, DiscardedFields: plan.Discarded, Blockers: plan.Blockers, Arguments: plan.Arguments, Media: plan.Media, VitalSelections: plan.Vitals, RecordChanges: planmodel.MergeRecordChanges(plan), CanApply: plan.ValidateDiscard(review.accepted) == nil}
}

// Run returns the verified survivor as the result's Record.
func Run(ctx context.Context, runtime write.Runtime, options Options) (write.Result, error) {
	return mergeWrite(options.Kind, options.Survivor, options.Other, options.Accepted).Run(ctx, runtime, write.Review{Expect: options.Expect, DryRun: options.DryRun, Required: true})
}
