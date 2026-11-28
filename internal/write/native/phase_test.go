package native

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestNativePhaseCreatesAndReleasesEachBudget(t *testing.T) {
	parent := t.Context()
	const limit = time.Minute
	var previous time.Time
	for value := range 2 {
		var phase context.Context
		before := time.Now()
		got, err := runNativePhase(parent, limit, func(ctx context.Context) (int, error) {
			phase = ctx
			deadline, ok := ctx.Deadline()
			if !ok || deadline.Before(before.Add(limit)) || deadline.After(time.Now().Add(limit)) {
				t.Fatal("phase did not receive its full budget", deadline)
			}
			if !previous.IsZero() && !deadline.After(previous) {
				t.Fatal("next phase reused the previous deadline", previous, deadline)
			}
			previous = deadline
			return value, nil
		})
		if err != nil || got != value || !errors.Is(phase.Err(), context.Canceled) || parent.Err() != nil {
			t.Fatal("phase result or context cleanup", got, err, phase.Err(), parent.Err())
		}
	}
}

func TestNativePhasePreservesEarlierCommandDeadline(t *testing.T) {
	deadline := time.Now().Add(time.Hour)
	parent, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	sentinel := errors.New("phase failed")
	value, err := runNativePhase(parent, 2*time.Hour, func(ctx context.Context) (string, error) {
		if got, ok := ctx.Deadline(); !ok || !got.Equal(deadline) {
			t.Fatal("phase extended the command deadline", got, deadline)
		}
		return "partial", sentinel
	})
	if value != "partial" || !errors.Is(err, sentinel) {
		t.Fatal("phase lost its callback result", value, err)
	}
}

func TestNativePhasePreservesCancellationAndExpiredBudget(t *testing.T) {
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		name   string
		parent context.Context
		limit  time.Duration
		want   error
	}{
		{"canceled command", canceled, time.Hour, context.Canceled},
		{"expired phase", t.Context(), 0, context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := runNativePhase(tc.parent, tc.limit, func(ctx context.Context) (int, error) {
				return 0, ctx.Err()
			})
			if !errors.Is(err, tc.want) {
				t.Fatal("phase lost cancellation", err)
			}
		})
	}
}
