package cli

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func TestNotePatchKeepsLinksAndChecksTheReviewedRecord(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "notes", `{"handle":"n1","gramps_id":"N1","text":{"string":"É🔎link!","tags":[{"name":"bold","value":1,"ranges":[[0,2],[6,7]]},{"name":"link","ranges":[[2,6]],"value":"https://example.org","future":9007199254740993}]},"private":true}`)
	args := []string{"notes", "patch", "N1", "--before", "link", "--text", "文字\n"}
	preview := executeImport(t, base, append(slices.Clone(args), "--dry-run")...)
	hash := preview.Str("review_hash")
	if hash == "" || len(mutations(fake.Requests())) != 0 {
		t.Fatal(preview)
	}
	apply := append(slices.Clone(args), "--expect", hash)
	executeImport(t, base, apply...)
	got := fake.Record(resource.Notes, "n1")
	text := got.Obj("text")
	tags := resource.List(text["tags"])
	if text.Str("string") != "É🔎文字\nlink!" || got["private"] != true || len(tags) != 2 || fmt.Sprint(tags[0]["ranges"]) != "[[0 2] [9 10]]" || fmt.Sprint(tags[1]["ranges"]) != "[[5 9]]" || tags[1].Str("value") != "https://example.org" || tags[1].Str("future") != "9007199254740993" {
		t.Fatal(got)
	}
	if _, _, err := execute(t, "", append(base, apply...)...); err == nil || len(mutations(fake.Requests())) != 1 {
		t.Fatal("stale review replayed", err)
	}
	executeImport(t, base, "notes", "patch", "N1", "--replace", "link", "--text", "lien 🔎")
	executeImport(t, base, "notes", "patch", "N1", "--after", "lien 🔎", "--text", " ")
	if _, _, err := execute(t, "\nend\n", append(base, "notes", "patch", "N1", "--append", "--text", "@-")...); err != nil {
		t.Fatal(err)
	}
	text = fake.Record(resource.Notes, "n1").Obj("text")
	tags = resource.List(text["tags"])
	if text.Str("string") != "É🔎文字\nlien 🔎 !\nend\n" || fmt.Sprint(tags[0]["ranges"]) != "[[0 2] [12 13]]" || fmt.Sprint(tags[1]["ranges"]) != "[[5 11]]" {
		t.Fatal(text)
	}
}

func TestNotePatchRejectsAmbiguousAndDestructiveEdits(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "notes", `{"handle":"n1","gramps_id":"N1","text":{"string":"aaa note","tags":[{"name":"link","value":"https://example.org","ranges":[[4,8]]}]}}`)
	for _, tt := range []struct{ anchor, text, want string }{
		{"absent", "x", "exactly once"}, {"aa", "x", "exactly once"}, {"", "x", "nonempty"}, {" note", "x", "boundary"}, {"note", "", "erase"}, {"aaa note", "", "empty"}, {"a n", "\xff", "UTF-8"},
	} {
		_, _, err := execute(t, "", append(base, "notes", "patch", "N1", "--replace", tt.anchor, "--text", tt.text)...)
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%q: %v", tt.anchor, err)
		}
	}
	executeImport(t, base, "notes", "patch", "N1", "--replace", " note", "--text", " note")
	if len(mutations(fake.Requests())) != 0 {
		t.Fatal("wrote on refusal or no-op")
	}
}
