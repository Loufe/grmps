package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func TestNoteNormalizationReviewsDecodesRetypesAndCheckpoints(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "notes", `{"handle":"n1","gramps_id":"N1","type":"Source text","text":{"string":"Robert&apos;s wife","tags":[{"name":"bold","ranges":[[14,18]]}]},"future":9007199254740993}`)
	fake.SeedJSON(t, "notes", `{"handle":"n2","gramps_id":"N2","type":"Source text","text":{"string":"Plain text","tags":[]}}`)
	fake.SeedJSON(t, "notes", `{"handle":"n3","gramps_id":"N3","type":"Research","text":{"string":"A &amp; B","tags":[{"name":"link","value":"https://example.org","ranges":[[3,5]]}]}}`)
	fake.SeedJSON(t, "notes", `{"handle":"n4","gramps_id":"N4","type":"Research","text":{"string":"Already clean","tags":[]}}`)
	list := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(list, []byte("# selected notes\nN2\nN3 N4\n"), 0600); err != nil {
		t.Fatal(err)
	}
	selection := []string{"notes", "normalize", "N1", "@" + list, "--decode-entities", "--retype", "Source text=Source Text"}
	if _, _, err := execute(t, "", append(base, selection...)...); err == nil || !strings.Contains(err.Error(), "--expect") {
		t.Fatal("unreviewed normalization was allowed", err)
	}
	preview := executeImport(t, base, append(selection, "--dry-run")...)
	changes := fmt.Sprint(preview["changes"])
	if preview.Str("count") != "2" || !strings.Contains(changes, "N1") || !strings.Contains(changes, "from:Source text to:Source Text") || !strings.Contains(changes, "&apos;") {
		t.Fatal("unexpected review", preview)
	}
	if fmt.Sprint(preview["unchanged"]) != "[N4]" || !strings.Contains(fmt.Sprint(preview["skipped"]), "N3") || !strings.Contains(fmt.Sprint(preview["skipped"]), "inside entity") {
		t.Fatal("ambiguous styled note was not skipped", preview)
	}
	if len(mutations(fake.Requests())) != 0 {
		t.Fatal("dry run wrote")
	}

	stale := fake.Record(resource.Notes, "n2")
	stale["type"] = "Transcript"
	fake.Seed(t, "notes", stale)
	if _, _, err := execute(t, "", append(append(base, selection...), "--expect", preview.Str("review_hash"))...); err == nil || len(mutations(fake.Requests())) != 0 {
		t.Fatal("stale review executed", err)
	}
	stale["type"] = "Source text"
	fake.Seed(t, "notes", stale)
	reviewed := append(append(base, selection...), "--expect", preview.Str("review_hash"))
	if _, _, err := execute(t, "", append(slices.Clone(reviewed), "--max-record-changes", "1")...); ExitCode(err) != ExitUsage || !strings.Contains(fmt.Sprint(err), "up to 2 records, exceeding --max-record-changes 1; no write sent") || len(mutations(fake.Requests())) != 0 {
		t.Fatal("normalization past the record limit was not refused before writing", err)
	}

	out, diagnostics, err := execute(t, "", append(append(base, selection...), "--expect", preview.Str("review_hash"))...)
	if err != nil || !strings.Contains(out, `"completed":2`) || !strings.Contains(out, `"verified":true`) {
		t.Fatal(out, diagnostics, err)
	}
	first := fake.Record(resource.Notes, "n1")
	if first.Obj("text").Str("string") != "Robert's wife" || fmt.Sprint(first.Obj("text")["tags"]) != "[map[name:bold ranges:[[9 13]]]]" || first.Str("type") != "Source Text" || first.Str("future") != "9007199254740993" {
		t.Fatal("note was not normalized losslessly", first)
	}
	if fake.Record(resource.Notes, "n2").Str("type") != "Source Text" || fake.Record(resource.Notes, "n3").Obj("text").Str("string") != "A &amp; B" {
		t.Fatal("wrong notes changed")
	}
}
