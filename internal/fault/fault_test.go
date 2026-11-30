package fault

import (
	"errors"
	"fmt"
	"testing"
)

func TestErrorsRetainCodesCausesAndSpecificInnerCategories(t *testing.T) {
	for _, tc := range []struct {
		wrap func(error) error
		code Code
	}{
		{InvalidInput, InvalidInputCode}, {Ambiguous, AmbiguousCode},
		{StaleReview, StaleReviewCode}, {PendingMutation, PendingMutationCode},
	} {
		if tc.wrap(nil) != nil {
			t.Fatal("typing success introduced an error", tc.code)
		}
		cause := errors.New("same wording across every domain category")
		typed := tc.wrap(cause)
		wrapped := fmt.Errorf("outer operation: %w", errors.Join(typed, errors.New("additional detail")))
		var domain *Error
		if !errors.Is(wrapped, cause) || !errors.As(wrapped, &domain) || domain.Code != tc.code || typed.Error() != cause.Error() {
			t.Fatal("typing lost a wrapped cause or specific category", wrapped, domain)
		}
		// Retyping an existing domain error must return the exact outer instance.
		unchanged, ok := InvalidInput(wrapped).(interface{ Unwrap() error })
		original := wrapped.(interface{ Unwrap() error })
		if !ok || unchanged != original {
			t.Fatal("typing replaced an existing error instance", wrapped, unchanged)
		}
	}
}
