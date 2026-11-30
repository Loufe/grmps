package merge

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/observe"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/write"
)

// testSession acquires a session on writer under a private lock.
func testSession(t *testing.T, writer gramps.Writer) *write.Session {
	t.Helper()
	session, err := write.NewRuntime(writer, filepath.Join(t.TempDir(), "write.lock")).Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(session.Close)
	return session
}

func seedTaggedNotes(t *testing.T) *grampsfake.Server {
	fake := grampsfake.New(t)
	fake.SeedJSON(t, "tags", `{"handle":"t1","name":"Survivor"}`)
	fake.SeedJSON(t, "tags", `{"handle":"t2","name":"Other"}`)
	fake.SeedJSON(t, "notes", `{"handle":"n1","gramps_id":"N1","text":{"string":"First","tags":[]},"tag_list":["t2"]}`)
	fake.SeedJSON(t, "notes", `{"handle":"n2","gramps_id":"N2","text":{"string":"Second","tags":[]},"tag_list":["t2"]}`)
	return fake
}

func TestTagMergeChecksEveryOriginalBeforeTheFirstWrite(t *testing.T) {
	fake := seedTaggedNotes(t)
	plan, err := prepareTagMerge(t.Context(), fake.Client(), "t1", "t2")
	if err != nil || len(plan.Moves) != 2 {
		t.Fatal(plan, err)
	}
	changed := fake.Record(resource.Notes, plan.Moves[1].Before.Str("handle"))
	changed["text"] = map[string]any{"string": "External correction", "tags": []any{}}
	fake.Seed(t, "notes", changed)
	if _, err := mergeTags(t.Context(), testSession(t, fake.Writer()), plan); err == nil || !strings.Contains(err.Error(), "no write sent") {
		t.Fatal("a record changed since preparation did not stop the merge before its first write", err)
	}
	for _, request := range fake.Requests() {
		if request.Method != "GET" {
			t.Fatal("tag merge wrote before checking every original", request)
		}
	}
}

func TestTagMergeReportsEachStepOnce(t *testing.T) {
	fake := seedTaggedNotes(t)
	plan, err := prepareTagMerge(t.Context(), fake.Client(), "t1", "t2")
	if err != nil {
		t.Fatal(err)
	}
	progress := []string{}
	ctx := observe.With(context.Background(), func(event observe.Event) {
		if event.Kind == "progress" {
			progress = append(progress, event.Message)
		}
	})
	if _, err := mergeTags(ctx, testSession(t, fake.Writer()), plan); err != nil {
		t.Fatal(err)
	}
	if len(progress) != 3 {
		t.Fatalf("progress was not reported once per move and deletion: %q", progress)
	}
	for i, message := range progress {
		if !strings.HasPrefix(message, fmt.Sprintf("Step %d/3: ", i+1)) {
			t.Fatalf("unexpected progress %q", progress)
		}
	}
	if fmt.Sprint(fake.Record(resource.Notes, "n2")["tag_list"]) != "[t1]" || len(fake.Records(resource.Tags)) != 1 {
		t.Fatal("tags were not merged", fake.Record(resource.Notes, "n2"), fake.Records(resource.Tags))
	}
}
