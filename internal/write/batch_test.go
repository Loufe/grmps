package write

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
)

func TestBatchCancellationReportsRemainingSteps(t *testing.T) {
	for _, beforeStart := range []bool{true, false} {
		t.Run(fmt.Sprint(beforeStart), func(t *testing.T) {
			plan := NoteNormalizePlan{Changes: []NoteNormalization{
				{Before: resource.Object{"handle": "n1"}, After: resource.Object{"handle": "n1"}},
				{Before: resource.Object{"handle": "n2"}, After: resource.Object{"handle": "n2"}},
			}}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if beforeStart {
				cancel()
			}
			calls := 0
			session := testSession(t, offlineWriter())
			change, err := session.Declare(len(plan.Changes))
			if err != nil {
				t.Fatal(err)
			}
			result, err := session.RunBatch(ctx, change, plan.StepLabels(), func(int) (Result, error) {
				calls++
				cancel()
				return Result{Outcome: planmodel.Outcome{Outcome: "updated", Verified: true, Affected: []planmodel.Record{{Type: "note", Handle: "n1", Outcome: "updated", Verified: true}}}}, nil
			})
			if !errors.Is(err, context.Canceled) {
				t.Fatal("batch ignored cancellation", result, err)
			}
			if beforeStart {
				if calls != 0 {
					t.Fatal("canceled batch dispatched")
				}
				return
			}
			if calls != 1 || result.Value.(BatchProgress).Completed != 1 || result.Outcome.Outcome != "partial" || result.Outcome.Verified {
				t.Fatal("batch advanced after cancellation", result, calls)
			}
			var failure *OutcomeError
			if !errors.As(err, &failure) || failure.Details.(BatchFailure).Completed != 1 || failure.Details.(BatchFailure).Pending != nil || len(failure.Details.(BatchFailure).Remaining) != 1 {
				t.Fatal("failure misstates pending work", err)
			}
		})
	}
}
