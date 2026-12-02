package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

// nativeMerges combines list items, redirects owners, and removes the loser; fail drops the response before or after commit.
func nativeMerges(t *testing.T, fake *grampsfake.Server, fail func(kind, survivor, other string, committed bool) bool) *atomic.Int32 {
	t.Helper()
	var posts atomic.Int32
	fake.Override("POST /api/{collection}/{survivor}/merge/{other}", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		name, survivor, other := r.PathValue("collection"), r.PathValue("survivor"), r.PathValue("other")
		if fail != nil && fail(name, survivor, other, false) {
			http.Error(w, "lost", http.StatusBadGateway)
			return
		}
		posts.Add(1)
		var kind resource.Type
		if err := kind.UnmarshalText([]byte(name)); err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		stored, removed := fake.Record(kind, survivor), fake.Record(kind, other)
		for field, value := range removed {
			items, isList := value.([]any)
			if !isList {
				continue
			}
			merged, _ := stored[field].([]any)
			for _, item := range items {
				if !slices.ContainsFunc(merged, func(existing any) bool { return reflect.DeepEqual(existing, item) }) {
					merged = append(merged, item)
				}
			}
			stored[field] = merged
		}
		resource.RedirectReferences(stored, kind, other, survivor)
		fake.Seed(t, name, stored)
		for _, collection := range []resource.Type{resource.People, resource.Families, resource.Events, resource.Sources, resource.Citations, resource.Notes} {
			for _, record := range fake.Records(collection) {
				if len(resource.ReferenceLocations(record, kind, other)) == 0 {
					continue
				}
				resource.RedirectReferences(record, kind, other, survivor)
				for _, list := range []string{"note_list", "citation_list"} {
					if handles := resource.HandleValues(record, list); len(handles) > 0 {
						record[list] = resource.StringArray(slices.Compact(handles))
					}
				}
				fake.Seed(t, collection.Name, record)
			}
		}
		remove := httptest.NewRequest("DELETE", "/api/"+name+"/"+other, nil)
		next(httptest.NewRecorder(), remove)
		if fail != nil && fail(name, survivor, other, true) {
			http.Error(w, "lost", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		testcheck.Check(t).Result(fmt.Fprint(w, `{}`))
	})
	return &posts
}

func seedDuplicateCitations(t *testing.T, fake *grampsfake.Server) {
	fake.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Parish registers","author":"Parish","pubinfo":"Volume 3","note_list":[]}`)
	for _, body := range []string{
		`{"handle":"c2","gramps_id":"C2","source_handle":"s1","page":"p. 12, entry 8","confidence":2,"note_list":["n2"],"media_list":[],"tag_list":[],"attribute_list":[]}`,
		`{"handle":"c1","gramps_id":"C1","source_handle":"s1","page":"p. 12, entry 8","confidence":2,"note_list":["n1"],"media_list":[],"tag_list":[],"attribute_list":[]}`,
		`{"handle":"c10","gramps_id":"C10","source_handle":"s1","page":"p. 12, entry 8","confidence":2,"note_list":["n3"],"media_list":[],"tag_list":[],"attribute_list":[]}`,
		`{"handle":"c4","gramps_id":"C4","source_handle":"s1","page":"p. 13","confidence":2,"note_list":[],"media_list":[],"tag_list":[],"attribute_list":[]}`,
		`{"handle":"c5","gramps_id":"C5","source_handle":"s1","page":"p. 13","confidence":3,"note_list":[],"media_list":[],"tag_list":[],"attribute_list":[]}`,
	} {
		fake.SeedJSON(t, "citations", body)
	}
	for i, text := range []string{"Imported entry note", "Imported entry note", "Imported  entry note"} {
		fake.SeedJSON(t, "notes", fmt.Sprintf(`{"handle":"n%d","gramps_id":"N%d","type":"General","text":{"string":%q,"tags":[]},"tag_list":[]}`, i+1, i+1, text))
	}
	fake.SeedJSON(t, "events", `{"handle":"e1","gramps_id":"E1","type":"Birth","citation_list":["c1"]}`)
	fake.SeedJSON(t, "events", `{"handle":"e2","gramps_id":"E2","type":"Birth","citation_list":["c2","c4"]}`)
	fake.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","primary_name":{"first_name":"Anne","citation_list":["c10","c5"]},"event_ref_list":[],"birth_ref_index":-1,"death_ref_index":-1}`)
}

func TestCitationDuplicateMergesReviewWholeSelectionAndCheckpoint(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	seedDuplicateCitations(t, fake)
	posts := nativeMerges(t, fake, nil)
	selection := []string{"citations", "merge-duplicates", "--group", "C2,C1,C10", "--group", "C4,C5"}

	blocked := executeImport(t, base, append(selection, "--dry-run")...)
	if blocked["can_apply"] != false || !strings.Contains(fmt.Sprint(blocked["groups"]), "no longer has metadata equivalent") {
		t.Fatal("inequivalent group was not blocked", blocked)
	}
	if _, _, err := execute(t, "", append(append(base, selection...), "--expect", blocked.Str("review_hash"))...); err == nil || posts.Load() != 0 {
		t.Fatal("blocked selection executed", err)
	}
	if _, _, err := execute(t, "", append(base, "citations", "merge-duplicates", "--group", "C2,C1")...); err == nil || !strings.Contains(err.Error(), "--expect") {
		t.Fatal("execution without review was allowed", err)
	}

	selection = append(selection, "--skip-blocked")
	preview := executeImport(t, base, append(selection, "--dry-run")...)
	assertDuplicateCitationReview(t, preview)

	stale := fake.Record(resource.Citations, "c2")
	stale["page"] = "p. 12, entry 9"
	fake.Seed(t, "citations", stale)
	if _, _, err := execute(t, "", append(append(base, selection...), "--expect", preview.Str("review_hash"))...); err == nil || posts.Load() != 0 {
		t.Fatal("stale review executed", err)
	}
	stale["page"] = "p. 12, entry 8"
	fake.Seed(t, "citations", stale)

	firstPairReads := func() int {
		reads := 0
		for _, request := range fake.Requests() {
			if request.Method == "GET" && request.Path == "/api/citations/c2" && request.Query.Get("backlinks") == "true" {
				reads++
			}
		}
		return reads
	}
	before := firstPairReads()
	out, diagnostics, err := execute(t, "", append(append(base, selection...), "--expect", preview.Str("review_hash"))...)
	if err != nil || posts.Load() != 3 || !strings.Contains(out, `"completed":3`) {
		t.Fatal(out, diagnostics, err)
	}
	if reads := firstPairReads() - before; reads != 1 {
		t.Fatal("the first pair was not prepared once under the lock and merged from that review; backlink reads:", reads)
	}
	if fake.Record(resource.Citations, "c2") != nil || fake.Record(resource.Citations, "c10") != nil || fake.Record(resource.Notes, "n2") != nil || fake.Record(resource.Notes, "n3") == nil {
		t.Fatal("wrong records removed")
	}
	if fmt.Sprint(fake.Record(resource.Events, "e2")["citation_list"]) != "[c1 c4]" || !strings.Contains(fmt.Sprint(fake.Record(resource.People, "p1")["primary_name"]), "[c1 c5]") {
		t.Fatal("owners were not redirected", fake.Record(resource.Events, "e2"), fake.Record(resource.People, "p1"))
	}
	if fmt.Sprint(fake.Record(resource.Citations, "c1")["note_list"]) != "[n1 n3]" {
		t.Fatal("survivor notes wrong", fake.Record(resource.Citations, "c1"))
	}
}

// Each merge in a group commits its two candidates and the records that
// referenced the removed one, and its note merges their notes and owners, so
// the limit counts them all rather than one record per merge.
func TestCitationDuplicateMergesRefuseMoreRecordChangesThanTheLimit(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	seedDuplicateCitations(t, fake)
	posts := nativeMerges(t, fake, nil)
	selection := []string{"citations", "merge-duplicates", "--group", "C2,C1,C10"}
	preview := executeImport(t, base, append(selection, "--dry-run")...)
	// C2 into C1 changes C1, C2 and E2, not E1, which cites only C1; C10 into C1 changes C1, C10 and P1; N2 into N1 changes both notes and C1.
	if preview["can_apply"] != true || preview.Str("record_changes") != "9" {
		t.Fatal("duplicate merge preview did not bound every changed record", preview)
	}
	args := append(append(slices.Clone(base), selection...), "--expect", preview.Str("review_hash"), "--max-record-changes")
	if _, _, err := execute(t, "", append(slices.Clone(args), "8")...); err == nil || !strings.Contains(err.Error(), "--max-record-changes 8") || posts.Load() != 0 {
		t.Fatal("duplicate merges over the record-change limit were sent", err, posts.Load())
	}
	if out, diagnostics, err := execute(t, "", append(args, "9")...); err != nil || posts.Load() != 3 {
		t.Fatal("duplicate merges within the record-change limit were refused", out, diagnostics, err)
	}
}

func TestCitationDuplicateMergesStopAtUncertainMergeWithoutRetry(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	seedDuplicateCitations(t, fake)
	posts := nativeMerges(t, fake, func(_, _, other string, committed bool) bool { return committed && other == "c10" })
	audit := `{"records":[{"id":"sha256:a","rule":"citation-duplicate","records":[{"type":"citation","handle":"c1"},{"type":"citation","handle":"c10"},{"type":"citation","handle":"c2"}]},{"id":"sha256:b","rule":"note-duplicate","records":[{"type":"note","handle":"n1"}]}]}`
	path := filepath.Join(t.TempDir(), "audit.json")
	if err := os.WriteFile(path, []byte(audit), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := execute(t, "", append(base, "citations", "merge-duplicates", "--findings", "@"+path, "--finding", "sha256:missing", "--dry-run")...); err == nil {
		t.Fatal("missing finding was ignored")
	}
	selection := []string{"citations", "merge-duplicates", "--findings", "@" + path, "--finding", "sha256:a"}
	preview := executeImport(t, base, append(selection, "--dry-run")...)
	if fmt.Sprint(preview["count"]) != "1" {
		t.Fatal("findings were not selected", preview)
	}
	out, _, err := execute(t, "", append(append(base, selection...), "--expect", preview.Str("review_hash"))...)
	if err == nil || posts.Load() != 2 || !strings.Contains(out, `"outcome":"uncertain"`) {
		t.Fatal("uncertain merge was not reported or was retried", out, err, posts.Load())
	}
	var failure resource.Object
	err = jsoninput.Decode([]byte(out), &failure)
	if details := failure.Obj("details"); err != nil || details.Str("completed") != "1" || details.Obj("pending").Str("gramps_id") != "C10" || details.Obj("pending").Obj("into").Str("gramps_id") != "C1" || len(resource.List(details["remaining"])) != 2 {
		t.Fatal("failure lost the pending merge", out, err)
	}
}

func TestCitationDuplicateMergesNameStaleGroups(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	seedDuplicateCitations(t, fake)
	audit := `{"records":[{"id":"sha256:a","rule":"citation-duplicate","records":[{"type":"citation","handle":"c1"},{"type":"citation","handle":"c99","gramps_id":"C99"},{"type":"citation","handle":"c2"}]},{"id":"sha256:b","rule":"citation-duplicate","records":[{"type":"citation","handle":"c98"},{"type":"citation","handle":"c4"}]}]}`
	path := filepath.Join(t.TempDir(), "audit.json")
	if err := os.WriteFile(path, []byte(audit), 0600); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"--findings", "@" + path}, "group 1 has no citation C99 (remaining: C1, C2); group 2 has no citation handle c98 (remaining: C4)"},
		{[]string{"--group", "C4,C5", "--group", "C2,C77"}, "group 2 has no citation C77 (remaining: C2)"},
	} {
		_, _, err := execute(t, "", append(append(base, "citations", "merge-duplicates", "--dry-run"), test.args...)...)
		if err == nil || !strings.Contains(err.Error(), test.want) || !strings.Contains(err.Error(), "rerun audit run --rule citation-duplicate") {
			t.Fatalf("stale group was not named for %v: %v", test.args, err)
		}
	}
}

func TestSourceAndNoteDuplicateMergesUseTheirAuditIdentity(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	posts := nativeMerges(t, fake, nil)
	text := "Baptism register entry for a synthetic child, recorded by the parish clerk with both parents and two sponsors named."
	for i, body := range []string{text, text, "  " + text, "Short note"} {
		fake.SeedJSON(t, "notes", fmt.Sprintf(`{"handle":"n%d","gramps_id":"N%d","type":"Transcript","text":{"string":%q,"tags":[]},"tag_list":[]}`, i+1, i+1, body))
	}
	for _, body := range []string{
		`{"handle":"s2","gramps_id":"S2","title":"Parish registers","author":"Parish","pubinfo":"Volume 3","note_list":["n2"],"media_list":[],"tag_list":[],"attribute_list":[],"reporef_list":[]}`,
		`{"handle":"s1","gramps_id":"S1","title":"Parish registers","author":"Parish","pubinfo":"Volume 3","note_list":["n1"],"media_list":[],"tag_list":[],"attribute_list":[],"reporef_list":[]}`,
		`{"handle":"s3","gramps_id":"S3","title":"Parish registers","author":"Parish","pubinfo":"Volume 4","note_list":[],"media_list":[],"tag_list":[],"attribute_list":[],"reporef_list":[]}`,
	} {
		fake.SeedJSON(t, "sources", body)
	}
	fake.SeedJSON(t, "citations", `{"handle":"c1","gramps_id":"C1","source_handle":"s2","page":"p. 1","note_list":["n3"],"media_list":[],"tag_list":[],"attribute_list":[]}`)
	fake.SeedJSON(t, "events", `{"handle":"e1","gramps_id":"E1","type":"Baptism","note_list":["n4"],"citation_list":[]}`)

	blocked := executeImport(t, base, "sources", "merge-duplicates", "--group", "S1,S3", "--dry-run")
	if blocked["can_apply"] != false || !strings.Contains(fmt.Sprint(blocked["groups"]), "no longer has metadata equivalent") {
		t.Fatal("inequivalent sources were not blocked", blocked)
	}
	preview := executeImport(t, base, "sources", "merge-duplicates", "--group", "S2,S1", "--dry-run")
	group := resource.List(preview["groups"])[0]
	if preview["can_apply"] != true || group.Obj("survivor").Str("title") != "Parish registers" || group.Obj("survivor").Str("gramps_id") != "S1" || preview.Obj("removed").Str("notes") != "1" {
		t.Fatal("unexpected source review", preview)
	}
	out, diagnostics, err := execute(t, "", append(base, "sources", "merge-duplicates", "--group", "S2,S1", "--expect", preview.Str("review_hash"))...)
	if err != nil || posts.Load() != 2 || fake.Record(resource.Sources, "s2") != nil || fake.Record(resource.Notes, "n2") != nil || fake.Record(resource.Citations, "c1").Str("source_handle") != "s1" {
		t.Fatal("source group was not merged and redirected", out, diagnostics, err)
	}

	short := executeImport(t, base, "notes", "merge-duplicates", "--group", "N1,N4", "--dry-run")
	if short["can_apply"] != false || !strings.Contains(fmt.Sprint(short["groups"]), "N4 has no identity compared by note-duplicate") {
		t.Fatal("boilerplate note was grouped", short)
	}
	notes := executeImport(t, base, "notes", "merge-duplicates", "--group", "N3,N1", "--dry-run")
	if notes["can_apply"] != false || fmt.Sprint(notes["discarded_fields"]) != "[text]" || resource.List(notes["groups"])[0].Obj("survivor").Str("type") != "Transcript" || resource.List(notes["groups"])[0].Obj("survivor").Obj("text").Str("string") == "" {
		t.Fatal("normalized note text was not reviewed as a discard", notes)
	}
	notes = executeImport(t, base, "notes", "merge-duplicates", "--group", "N3,N1", "--accept-discard", "text", "--dry-run")
	if _, _, err := execute(t, "", append(base, "notes", "merge-duplicates", "--group", "N3,N1", "--accept-discard", "text", "--expect", notes.Str("review_hash"))...); err != nil || fake.Record(resource.Notes, "n3") != nil || fmt.Sprint(fake.Record(resource.Citations, "c1")["note_list"]) != "[n1]" {
		t.Fatal("note group was not merged and redirected", err, fake.Record(resource.Citations, "c1"))
	}
}

func assertDuplicateCitationReview(t *testing.T, preview resource.Object) {
	t.Helper()
	groups := resource.List(preview["groups"])
	if preview["can_apply"] != true || len(groups) != 1 || len(resource.List(preview["skipped"])) != 1 || groups[0].Obj("survivor").Str("gramps_id") != "C1" {
		t.Fatal("unexpected review", preview)
	}
	if fmt.Sprint(groups[0]["others"]) != "[map[gramps_id:C2 handle:c2] map[gramps_id:C10 handle:c10]]" || preview.Obj("removed").Str("citations") != "2" || preview.Obj("removed").Str("notes") != "1" {
		t.Fatal("wrong survivor order or merge counts", preview)
	}
	notes := resource.List(groups[0]["notes"])
	if len(notes) != 1 || notes[0].Str("survivor") != "N1" || fmt.Sprint(notes[0]["others"]) != "[N2]" {
		t.Fatal("notes with different text were merged, or identical notes missed", notes)
	}
	if !strings.Contains(fmt.Sprint(groups[0]["incoming"]), "E2") || !strings.Contains(fmt.Sprint(groups[0]["incoming"]), "primary_name.citation_list") {
		t.Fatal("incoming owners missing from review", groups[0])
	}
}
