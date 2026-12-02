package write

import (
	"context"
	"errors"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
)

// Review is one invocation's binding to a dry run.
type Review struct {
	// Expect is the review_hash of the dry run the user inspected, if any.
	Expect string
	// DryRun previews the plan without taking the write lock.
	DryRun bool
	// Required refuses an apply without Expect.
	Required bool
	// RequiredBy names the flag that makes Expect required, when it is not
	// always required.
	RequiredBy string
}

// Validate checks the review before any request. It is the one statement of
// the required --expect rule: the CLI applies it when it sets up the write
// runtime, and workflows apply it again before their local work.
func (review Review) Validate() error {
	if !review.Required {
		return planmodel.ValidateReviewHash(review.Expect)
	}
	if review.RequiredBy != "" && !review.DryRun && review.Expect == "" {
		return fault.InvalidInput(errors.New(review.RequiredBy + " requires --expect review_hash from --dry-run; no write sent"))
	}
	return planmodel.ValidateExpectedReview(review.Expect, review.DryRun)
}

// Check refuses a plan whose hash differs from Expect; stale names what may
// have changed since the dry run.
func (review Review) Check(hash, stale string) error {
	if review.Expect != "" && review.Expect != hash {
		return fault.StaleReview(errors.New(stale + "; repeat the dry run and review its new hash"))
	}
	return nil
}

// ReviewFlow is one reviewed write workflow. A dry run prepares the plan
// without the write lock and previews it with its review hash. An apply
// prepares the plan once while holding the write lock, refuses it when its
// hash differs from the reviewed one and sends that same plan, so the plan
// sent is exactly the plan checked.
type ReviewFlow[P, R any] struct {
	// Prepare reads the live state and returns the plan and its review hash.
	Prepare func(context.Context, *gramps.Client) (P, string, error)
	// Stale reports a plan whose hash differs from --expect.
	Stale string
	// Preview presents a dry run's plan and its review hash.
	Preview func(P, string) (R, error)
	// Send dispatches the plan prepared under the session's lock.
	Send func(context.Context, *Session, P) (R, error)
}

// Run previews a dry run, or applies the plan while holding the shared write
// lock.
func (flow ReviewFlow[P, R]) Run(ctx context.Context, runtime Runtime, review Review) (R, error) {
	var zero R
	if err := review.Validate(); err != nil {
		return zero, err
	}
	if review.DryRun {
		plan, hash, err := flow.Prepare(ctx, runtime.Client())
		if err != nil {
			return zero, err
		}
		if err := review.Check(hash, flow.Stale); err != nil {
			return zero, err
		}
		return flow.Preview(plan, hash)
	}
	session, err := runtime.Acquire(ctx)
	if err != nil {
		return zero, err
	}
	defer session.Close()
	plan, hash, err := flow.Prepare(ctx, session.Client())
	if err != nil {
		return zero, err
	}
	if err := review.Check(hash, flow.Stale); err != nil {
		return zero, err
	}
	return flow.Send(ctx, session, plan)
}

// PreviewedPlan is a reviewed plan with a dry-run preview, a document like Result.Value, that shows the plan's hash.
type PreviewedPlan interface {
	ReviewHash() (string, error)
	Preview(hash string) output.Text
}

// PreviewHead begins every dry-run preview. ReviewHash is the value apply's --expect takes.
type PreviewHead struct {
	DryRun     bool   `json:"dry_run"`
	ReviewHash string `json:"review_hash,omitempty"`
}

// Reviewed is a ReviewFlow whose plan hashes and previews itself and whose
// Dispatch sends it through the session once the session may start a
// mutation. Its writes have no transaction receipt or conditional form, so the
// review is prepared again under the lock just before Dispatch (server gap:
// responses without stored state).
type Reviewed[P PreviewedPlan] struct {
	Prepare func(context.Context, *gramps.Client) (P, error)
	// Stale reports a plan prepared under the lock that differs from --expect.
	Stale    string
	Dispatch func(context.Context, *Session, P) (Result, error)
}

// Run previews a dry run, or applies the plan while holding the shared write
// lock.
func (r Reviewed[P]) Run(ctx context.Context, runtime Runtime, review Review) (Result, error) {
	return ReviewFlow[P, Result]{
		Prepare: func(ctx context.Context, client *gramps.Client) (P, string, error) {
			plan, err := r.Prepare(ctx, client)
			if err != nil {
				return plan, "", err
			}
			hash, err := plan.ReviewHash()
			return plan, hash, err
		},
		Stale: r.Stale,
		Preview: func(plan P, hash string) (Result, error) {
			return Result{Value: plan.Preview(hash)}, nil
		},
		Send: func(ctx context.Context, session *Session, plan P) (Result, error) {
			if err := session.Active(); err != nil {
				return Result{}, err
			}
			return r.Dispatch(ctx, session, plan)
		},
	}.Run(ctx, runtime, review)
}
