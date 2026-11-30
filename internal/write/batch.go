package write

import (
	"context"
	"errors"
	"fmt"

	"github.com/Loufe/grmps/internal/observe"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
)

// StepLabel names one step of a batch: its action on a record and, for a merge, the record it merges into.
type StepLabel struct {
	Action string `json:"action"`
	resource.RecordRef
	Into *resource.RecordRef `json:"into,omitempty"`
}

func (l StepLabel) String() string {
	label := l.Action + " " + l.RecordRef.String()
	if l.Into != nil {
		label += " into " + l.Into.String()
	}
	return label
}

// BatchProgress counts a batch's verified steps.
type BatchProgress struct {
	Completed int `json:"completed"`
	Total     int `json:"total"`
}

// BatchFailure is a stopped batch's failure details: the step that may have committed and the steps not yet verified, the pending one included.
type BatchFailure struct {
	BatchProgress
	Pending   *StepLabel  `json:"pending"`
	Remaining []StepLabel `json:"remaining"`
}

// RunBatch executes ordered, individually verified steps under the session's
// write lock; labels describe each step for progress and failure details.
// The first failure stops execution and reports the completed count, the step
// that may have committed and the steps not yet verified; nothing is retried.
// run sends under change, the workflow's declaration; a batch with more steps
// than it has sends left is refused before the first step.
func (s *Session) RunBatch(ctx context.Context, change Change, labels []StepLabel, run func(i int) (Result, error)) (Result, error) {
	return runBatch(ctx, change, labels, run)
}

// RunPlanBatch runs each step as its own verified plan in a batch, under one
// declaration of the steps' record changes and one more for each label past
// them. Every update's original is checked before the first write, as a plan
// checks its own, so a record changed since preparation stops the batch with
// nothing sent. Only the batch reports progress. Labels past the steps, such
// as a final deletion, run through extra with the same quiet context and
// declaration.
func (s *Session) RunPlanBatch(ctx context.Context, labels []StepLabel, steps []Step, extra func(ctx context.Context, i int, change Change) (Result, error)) (Result, error) {
	change, err := s.DeclareSteps(ctx, steps, len(labels)-len(steps))
	if err != nil {
		return Result{}, err
	}
	if err := checkPlanOriginals(ctx, s.client, steps); err != nil {
		return Result{}, err
	}
	quiet := observe.WithoutProgress(ctx)
	return runBatch(ctx, change, labels, func(i int) (Result, error) {
		if i >= len(steps) {
			return extra(quiet, i, change)
		}
		execution, err := s.executePlan(quiet, change, steps[i:i+1])
		return Result{Outcome: execution.Outcome, Diff: execution.Diff}, err
	})
}

func runBatch(ctx context.Context, change Change, labels []StepLabel, run func(i int) (Result, error)) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if err := change.covers(len(labels)); err != nil {
		return Result{}, err
	}
	progress := BatchProgress{Total: len(labels)}
	result := Result{Value: progress}
	parts := make([]planmodel.Outcome, 0, len(labels))
	stop := func(i int, pending *StepLabel, err error) (Result, error) {
		result.Outcome = Unchanged().Add(parts...).Failed()
		result.Outcome.Recovery = append(result.Outcome.Recovery, "Check the pending record and history list before preparing another batch")
		progress.Completed = i
		return result, &OutcomeError{Result: result.Outcome, Diff: result.Diff, Details: BatchFailure{BatchProgress: progress, Pending: pending, Remaining: labels[i:]}, Err: err}
	}
	for i, label := range labels {
		if err := ctx.Err(); err != nil {
			return stop(i, nil, err)
		}
		observe.Emit(ctx, observe.Event{Kind: "progress", Message: fmt.Sprintf("Step %d/%d: %v", i+1, len(labels), label)})
		next, err := run(i)
		if err != nil && next.Outcome.Outcome == "" {
			next.Outcome = FailureOutcome(err)
			if next.Outcome.Outcome == "" {
				next.Outcome = planmodel.Outcome{Outcome: planmodel.Unchanged, Affected: []planmodel.Record{}, Verified: false}
			}
		}
		parts = append(parts, next.Outcome)
		result.Diff = append(result.Diff, next.Diff...)
		if err != nil {
			var failure *OutcomeError
			if errors.As(err, &failure) {
				err = failure.Err
			}
			return stop(i, &label, err)
		}
		progress.Completed = i + 1
		result.Value = progress
	}
	result.Outcome = Unchanged().Add(parts...)
	return result, nil
}
