package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/write"
)

func TestPartialNoteLinksIdentifyCompletedAndUnfinishedTargets(t *testing.T) {
	t.Parallel()
	fake := grampsfake.New(t)
	for _, handle := range []string{"p1", "p2", "p3"} {
		fake.Seed(t, "people", resource.Object{"handle": handle, "gramps_id": "I" + strings.TrimPrefix(handle, "p"), "note_list": []any{}})
	}
	fake.Override("PUT /api/people/p2", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
		w.WriteHeader(http.StatusForbidden)
		testcheck.Check(t).Result(fmt.Fprint(w, `{}`))
	})
	people := resource.People
	targets := []write.Subject{
		{Ref: "person:I1", Kind: people, Record: resource.Object{"handle": "p1", "gramps_id": "I1", "note_list": []string{}}},
		{Ref: "person:I2", Kind: people, Record: resource.Object{"handle": "p2", "gramps_id": "I2", "note_list": []string{}}},
		{Ref: "person:I3", Kind: people, Record: resource.Object{"handle": "p3", "gramps_id": "I3", "note_list": []string{}}},
	}
	steps, _, err := write.NoteLinkSteps("n1", targets)
	if err != nil {
		t.Fatal(err)
	}
	execution, err := testWriteRuntime(t, fake.Writer()).Execute(context.Background(), steps)
	completed := execution.Records
	if len(completed) != 1 || err == nil || !strings.Contains(err.Error(), "step 2 of 3, update person:I2 (handle p2), failed: ") || !strings.Contains(err.Error(), ". Completed: update person:I1 (handle p1). Not started: update person:I3 (handle p3)") {
		t.Fatalf("missing partial completion details: %v %v", completed, err)
	}
	if writes := requestCalls(mutations(fake.Requests())); fmt.Sprint(writes) != "[PUT /api/people/p1 PUT /api/people/p2]" {
		t.Fatalf("wrong write order or continued after a failed link: %v", writes)
	}
	var apiErr *gramps.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusForbidden {
		t.Fatalf("multi-step failure lost its API error: %v", err)
	}
	if err := explain(err); !strings.Contains(err.Error(), "auth status --check") || !errors.As(err, &apiErr) {
		t.Fatalf("multi-step failure lost its role hint or API error: %v", err)
	}
}
