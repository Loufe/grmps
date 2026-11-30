package cli

import (
	"context"

	"strings"

	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
)

func TestDeleteBacklinksMergeReviewAndConflict(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "notes", `{"handle":"n1","gramps_id":"N1","type":"General","text":{"string":"Keep","tags":[]},"future":9007199254740993}`)
	server.SeedJSON(t, "notes", `{"handle":"n2","gramps_id":"N2","type":"General","text":{"string":"Other","tags":[]},"future":9007199254740995}`)
	server.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","note_list":["n1"],"primary_name":{"note_list":["n1"],"future":"keep"}}`)
	server.SeedJSON(t, "people", `{"handle":"p2","gramps_id":"I2","primary_name":{"note_list":["n2"]}}`)
	out, _, err := execute(t, "", append(base, "notes", "delete", "N1", "--dry-run")...)
	if err != nil || !strings.Contains(out, "primary_name.note_list[0]") || !strings.Contains(out, `"can_apply":false`) || len(mutations(server.Requests())) != 0 {
		t.Fatalf("backlinks: %s %v", out, err)
	}
	if _, _, err := execute(t, "", append(base, "notes", "delete", "N1")...); err == nil || len(mutations(server.Requests())) != 0 {
		t.Fatal("referenced note deleted")
	}
	// The merge commits I2, which references the removed note, and not I1,
	// which references only the survivor; the lost value keeps its digits.
	out, _, err = execute(t, "", append(base, "notes", "merge", "N1", "N2", "--dry-run")...)
	if err != nil || !strings.Contains(out, `"lost":9007199254740995`) || !strings.Contains(out, `"incoming":[{"type":"person","handle":"p2","gramps_id":"I2","paths":["primary_name.note_list[0]"]}]`) || !strings.Contains(out, `"record_changes":3`) || len(mutations(server.Requests())) != 0 {
		t.Fatalf("merge review: %s %v", out, err)
	}
	if _, _, err := execute(t, "", append(base, "people", "edit", "I1", "--remove", "note_list=N1", "--remove", "primary_name.note_list=N1")...); err != nil {
		t.Fatal(err)
	}
	plan, err := write.PrepareDelete(context.Background(), server.Client(), resource.Notes, []string{"N1"}, false)
	if err != nil {
		t.Fatal(err)
	}
	changed := server.Record(resource.Notes, "n1")
	changed["future"] = "intervening"
	server.Seed(t, "notes", changed)
	if _, err := write.Deletion(write.DeleteOptions{Kind: resource.Notes, Refs: []string{"N1"}}).Run(t.Context(), testWriteRuntime(t, server.Writer()), confirmedReview(t, plan)); err == nil || server.Record(resource.Notes, "n1") == nil {
		t.Fatal("changed note deleted")
	}
	out, _, err = execute(t, "", append(base, confirmedArgs(t, base, "notes", "delete", "N1")...)...)
	if err != nil || !strings.Contains(out, `"verified":true`) || server.Record(resource.Notes, "n1") != nil {
		t.Fatalf("delete: %s %v", out, err)
	}
}
