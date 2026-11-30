package write

import (
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func TestExecuteRefusesWholePlanBeforeCheckingOriginals(t *testing.T) {
	fake := grampsfake.New(t)
	source := Step{Type: resource.Sources, After: resource.Object{"handle": "s", "gramps_id": "S1", "title": "Register"}}
	family := Step{Type: resource.Families,
		Before: resource.Object{"handle": "f", "mother_handle": "p1", "child_ref_list": []any{}},
		After:  resource.Object{"handle": "f", "mother_handle": "p2", "child_ref_list": []any{}},
	}
	_, err := limitedSession(t, fake.Writer(), 3).Execute(t.Context(), []Step{source, family})
	if err == nil || !strings.Contains(err.Error(), "up to 4 records") || len(fake.Requests()) != 0 {
		t.Fatalf("executor did not reject the entire oversized set before reads/dispatch: error=%v requests=%v", err, fake.Requests())
	}
}
