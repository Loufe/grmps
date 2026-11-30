package write

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
)

func TestMayHaveCommittedPreservesUncertainOutcome(t *testing.T) {
	rejection := &gramps.APIError{StatusCode: http.StatusForbidden}
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"error Send did not classify", errors.New("unusable response"), true},
		{"rejected outcome", Rejected(rejection), false},
		{"uncertain readback", Unknown(resource.Media, nil, "inspect media", rejection), true},
		{"wrapped uncertain readback", fmt.Errorf("upload: %w", Unknown(resource.Media, nil, "inspect media", rejection)), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := MayHaveCommitted(tc.err); got != tc.want {
				t.Fatalf("MayHaveCommitted(%v) = %t; want %t", tc.err, got, tc.want)
			}
		})
	}
}
