package write

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/writetest"
)

func TestInterruptAfterWriteResponseFinishesVerification(t *testing.T) {
	notes := resource.Notes
	t.Run("update", func(t *testing.T) {
		server := grampsfake.New(t)
		server.Seed(t, "notes", resource.Object{"handle": "n1", "gramps_id": "N1", "type": "Research", "text": resource.Object{"string": "before", "tags": []any{}}, "tag_list": []any{}})
		writer, ctx := writetest.CancelAfterWrite(server)
		before := server.Record(resource.Notes, "n1")
		after, _ := resource.Clone(before)
		after.Obj("text")["string"] = "after"
		step := Step{Type: notes, Before: before, After: after}
		execution, err := testSession(t, writer).Execute(ctx, []Step{step})
		if err != nil || ctx.Err() == nil || !execution.Outcome.Verified || len(execution.Records) != 1 || execution.Records[0].Obj("text").Str("string") != "after" {
			t.Fatal("interrupted update was not verified", execution.Outcome, err)
		}
	})
	t.Run("multi-step create", func(t *testing.T) {
		server := grampsfake.New(t)
		writer, ctx := writetest.CancelAfterWrite(server)
		first, _ := Create(notes, writetest.Note("first"))
		second, _ := Create(notes, writetest.Note("second"))
		execution, err := testSession(t, writer).Execute(ctx, []Step{first, second})
		if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "Completed: create note") || len(execution.Records) != 1 || len(server.Records(resource.Notes)) != 1 {
			t.Fatal("interruption did not stop after the verified step", execution.Records, err)
		}
		if execution.Outcome.Outcome != "partial" || len(execution.Outcome.Affected) != 1 || !execution.Outcome.Affected[0].Verified || execution.Outcome.Affected[0].Handle != first.After.Str("handle") {
			t.Fatal("committed creation was left unverified", execution.Outcome)
		}
	})
	t.Run("delete", func(t *testing.T) {
		server := grampsfake.New(t)
		server.Seed(t, "notes", resource.Object{"handle": "n1", "gramps_id": "N1", "type": "Research", "text": resource.Object{"string": "gone", "tags": []any{}}, "tag_list": []any{}})
		writer, ctx := writetest.CancelAfterWrite(server)
		session := testSession(t, writer)
		change, err := session.Declare(1)
		if err != nil {
			t.Fatal(err)
		}
		result, err := session.DeleteRecord(ctx, change, notes, server.Record(resource.Notes, "n1"))
		if err != nil || ctx.Err() == nil || !result.Outcome.Verified || result.Outcome.Outcome != "deleted" {
			t.Fatal("interrupted deletion was not verified", result.Outcome, err)
		}
	})
}
