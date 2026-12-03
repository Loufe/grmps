package cli

import (
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func findingServer(t *testing.T) (*grampsfake.Server, []string) {
	t.Helper()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", grampsfake.Token)
	fake := grampsfake.New(t)
	return fake, []string{"--url", fake.URL, "--config", filepath.Join(t.TempDir(), "session.json")}
}

func findingIDs(t *testing.T, base []string, scope ...string) map[string]string {
	t.Helper()
	out, _, err := execute(t, "", append(append(base, "audit", "run"), scope...)...)
	if err != nil {
		t.Fatal(out, err)
	}
	var result resource.Object
	if err := jsoninput.Decode([]byte(out), &result); err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for _, finding := range resource.List(result["records"]) {
		ids[finding.Str("rule")] = finding.Str("id")
	}
	return ids
}

func reviewHashOf(t *testing.T, out string) string {
	t.Helper()
	var preview resource.Object
	if err := jsoninput.Decode([]byte(out), &preview); err != nil || preview.Str("review_hash") == "" {
		t.Fatal("no review hash", out, err)
	}
	return preview.Str("review_hash")
}

func TestAuditTaskRequiresReviewAndReusesTheOpenTaskForAFinding(t *testing.T) {
	t.Parallel()
	fake, base := findingServer(t)
	fake.SeedJSON(t, "people", `{"handle":"p","gramps_id":"I1","primary_name":{"first_name":"Ada"},"event_ref_list":[{"ref":"e1","role":"Primary"}],"note_list":[]}`)
	fake.SeedJSON(t, "events", `{"handle":"e1","gramps_id":"E1","type":"Birth","citation_list":[],"note_list":[]}`)
	ids := findingIDs(t, base, "--subject", "person:I1")
	place, uncited := ids["event-place-empty"], ids["event-uncited"]
	if place == "" || uncited == "" {
		t.Fatal(ids)
	}
	task := append(slices.Clone(base), "audit", "task", place, "--subject", "person:I1")
	for _, args := range [][]string{task, append(slices.Clone(base), "audit", "task", "sha256:"+strings.Repeat("a", 64), "--subject", "person:I1", "--dry-run")} {
		if out, _, err := execute(t, "", args...); err == nil || len(mutations(fake.Requests())) != 0 {
			t.Fatal("an unreviewed or absent finding created a task", out, err)
		}
	}
	out, _, err := execute(t, "", append(task, "--dry-run")...)
	if err != nil || len(mutations(fake.Requests())) != 0 {
		t.Fatal(out, err)
	}
	out, _, err = execute(t, "", append(task, "--text", "Check the parish register", "--expect", reviewHashOf(t, out))...)
	if err == nil {
		t.Fatal("changed reviewer text kept the earlier review hash", out)
	}
	out, _, err = execute(t, "", append(task, "--dry-run", "--text", "Check the parish register")...)
	if err != nil {
		t.Fatal(out, err)
	}
	out, _, err = execute(t, "", append(task, "--text", "Check the parish register", "--expect", reviewHashOf(t, out))...)
	if err != nil {
		t.Fatal(out, err)
	}
	text := assertAuditFindingTask(t, fake, place)
	out, _, err = execute(t, "", append(base, "people", "review", "I1", "--audit=false")...)
	if err != nil || !strings.Contains(out, `"title":"Review event-place-empty: event E1"`) {
		t.Fatal("people review omitted the finding task", out, err)
	}

	extend := append(slices.Clone(base), "audit", "task", place, uncited, "--subject", "person:I1")
	out, _, err = execute(t, "", append(extend, "--dry-run")...)
	if err != nil {
		t.Fatal(out, err)
	}
	if out, _, err = execute(t, "", append(extend, "--expect", reviewHashOf(t, out))...); err != nil {
		t.Fatal(out, err)
	}
	notes := fake.Records(resource.Notes)
	if len(fake.Records(resource.Sources)) != 1 || len(notes) != 1 || !strings.HasPrefix(notes[0].Obj("text").Str("string"), text+"\n\nAudit finding "+uncited) {
		t.Fatal("task was not reused", fake.Records(resource.Sources), notes)
	}
	start := len(fake.Requests())
	out, _, err = execute(t, "", append(extend, "--dry-run")...)
	if err != nil || !strings.Contains(out, `"steps":[]`) || len(mutations(fake.Requests()[start:])) != 0 {
		t.Fatal("recorded findings planned writes", out, err)
	}
}

func assertAuditFindingTask(t *testing.T, fake *grampsfake.Server, place string) string {
	t.Helper()
	tasks := fake.Records(resource.Sources)
	notes := fake.Records(resource.Notes)
	if len(tasks) != 1 || len(notes) != 1 || tasks[0].Str("title") != "Review event-place-empty: event E1" || resource.AttributeValue(tasks[0], "Status") != "Open" {
		t.Fatal("task", tasks, notes)
	}
	text := notes[0].Obj("text").Str("string")
	if notes[0].Str("type") != "To Do" || !strings.Contains(text, "Audit finding "+place+" (event-place-empty, review)") || !strings.Contains(text, "Recheck: audit run --subject person:I1 --rule event-place-empty") || !strings.Contains(text, "(handle e1, sha256:") || !strings.HasSuffix(text, "\n\nCheck the parish register") {
		t.Fatal("description", text)
	}
	description := notes[0].Str("handle")
	for _, kind := range []resource.Type{resource.People, resource.Events} {
		if !slices.Contains(resource.HandleValues(fake.Records(kind)[0], "note_list"), description) {
			t.Fatal("task subject not linked", kind)
		}
	}
	return text
}

func TestAuditRepairFillsOnlyTheReviewedFindingRecord(t *testing.T) {
	t.Parallel()
	fake, base := findingServer(t)
	fake.SeedJSON(t, "people", `{"handle":"p","gramps_id":"I1","event_ref_list":[{"ref":"e1","role":"Primary"}]}`)
	fake.SeedJSON(t, "events", `{"handle":"e1","gramps_id":"E1","type":"Baptism","citation_list":["c0"],"future":9007199254740993}`)
	fake.SeedJSON(t, "places", `{"handle":"pl","gramps_id":"P1","title":"Lakeview"}`)
	fake.SeedJSON(t, "sources", `{"handle":"s","gramps_id":"S1","title":"Parish register"}`)
	fake.SeedJSON(t, "citations", `{"handle":"c0","gramps_id":"C0","source_handle":"s","page":"p. 3, entry 9"}`)
	fake.SeedJSON(t, "citations", `{"handle":"c1","gramps_id":"C1","source_handle":"s","page":"p. 4, entry 2"}`)
	fake.SeedJSON(t, "events", `{"handle":"e2","gramps_id":"E2","type":"Burial","place":"pl","citation_list":[]}`)
	uncited := findingIDs(t, base, "--subject", "event:E2")["event-uncited"]
	ids := findingIDs(t, base, "--subject", "event:E1")
	repair := append(slices.Clone(base), "audit", "repair", ids["event-place-empty"], "--subject", "event:E1")
	for _, args := range [][]string{
		append(slices.Clone(repair), "--place", "P1", "--dry-run"),
		append(slices.Clone(repair), "--place", "P1", "--citation", "C1", "--date", "1900", "--dry-run"),
		append(slices.Clone(base), "audit", "repair", uncited, "--subject", "event:E2", "--place", "P1", "--citation", "C1", "--dry-run"),
	} {
		if out, _, err := execute(t, "", args...); err == nil {
			t.Fatal("invalid repair was planned", args, out)
		}
	}
	out, _, err := execute(t, "", append(repair, "--place", "P1", "--citation", "C1", "--dry-run")...)
	if err != nil || len(mutations(fake.Requests())) != 0 || !strings.Contains(out, `"field":"place"`) {
		t.Fatal(out, err)
	}
	hash := reviewHashOf(t, out)
	if _, _, err := execute(t, "", append(repair, "--place", "P1", "--citation", "C1")...); err == nil || len(mutations(fake.Requests())) != 0 {
		t.Fatal("repair ran without --expect", err)
	}
	if out, _, err = execute(t, "", append(repair, "--place", "P1", "--citation", "C1", "--expect", hash)...); err != nil {
		t.Fatal(out, err)
	}
	event := fake.Record(resource.Events, "e1")
	if event.Str("place") != "pl" || !slices.Equal(resource.HandleValues(event, "citation_list"), []string{"c0", "c1"}) || event.Str("future") != "9007199254740993" {
		t.Fatal("repair", event)
	}
	start := len(fake.Requests())
	if out, _, err := execute(t, "", append(repair, "--place", "P1", "--citation", "C1", "--expect", hash)...); err == nil || len(mutations(fake.Requests()[start:])) != 0 {
		t.Fatal("a repaired finding was applied again", out)
	}

	fake.SeedJSON(t, "media", `{"handle":"m","gramps_id":"O1","mime":"image/jpeg","desc":"Baptism register page","attribute_list":[],"citation_list":[],"note_list":[]}`)
	ids = findingIDs(t, base, "--subject", "media:O1", "--rule", "media-metadata-review")
	media := append(slices.Clone(base), "audit", "repair", ids["media-metadata-review"], "--subject", "media:O1", "--original-filename", "page-4.jpg", "--provenance", "Supplied scan of p. 4")
	out, _, err = execute(t, "", append(media, "--dry-run")...)
	if err != nil {
		t.Fatal(out, err)
	}
	// An edit to the media after review invalidates the hash.
	fake.SeedJSON(t, "media", `{"handle":"m","gramps_id":"O1","mime":"image/jpeg","desc":"Baptism register page, retitled","attribute_list":[],"citation_list":[],"note_list":[]}`)
	start = len(fake.Requests())
	if _, _, err := execute(t, "", append(media, "--expect", reviewHashOf(t, out))...); err == nil || len(mutations(fake.Requests()[start:])) != 0 {
		t.Fatal("stale media review wrote", err)
	}
	out, _, err = execute(t, "", append(media, "--dry-run")...)
	if err != nil {
		t.Fatal(out, err)
	}
	if out, _, err = execute(t, "", append(media, "--expect", reviewHashOf(t, out))...); err != nil {
		t.Fatal(out, err)
	}
	record := fake.Record(resource.Media, "m")
	if resource.AttributeValue(record, resource.OriginalFilenameAttribute) != "page-4.jpg" || resource.AttributeValue(record, "Provenance") != "Supplied scan of p. 4" || record["date"] != nil {
		t.Fatal("media repair", record)
	}
}

func TestAuditRepairRemovesOnlyRedundantAlternateNames(t *testing.T) {
	t.Parallel()
	fake, base := findingServer(t)
	fake.SeedJSON(t, "sources", `{"handle":"s","gramps_id":"S1","title":"Register"}`)
	fake.SeedJSON(t, "citations", `{"handle":"c","gramps_id":"C1","source_handle":"s","page":"p. 4"}`)
	fake.SeedJSON(t, "notes", `{"handle":"n","gramps_id":"N1","text":{"string":"Name recorded at registration."}}`)
	const redundant = `{"first_name":"Anna","type":"Birth Name","nick":"","citation_list":[],"note_list":[],"private":false}`
	seed := func(nickname string) {
		fake.SeedJSON(t, "people", `{"handle":"p","gramps_id":"I1","future":9007199254740993,
			"primary_name":{"first_name":"Anna","type":"Birth Name","nick":"`+nickname+`","citation_list":["c"],"note_list":[],"private":false},
			"alternate_names":[`+redundant+`,`+redundant+`,
				{"first_name":"Anna","type":"Birth Name","nick":"","citation_list":[],"note_list":["n"],"private":false},
				{"first_name":"Anna","type":"Also Known As","nick":"","citation_list":[],"note_list":[],"private":false},
				{"first_name":"Anna","type":"Birth Name","nick":"","citation_list":[],"note_list":[],"private":true},
				{"first_name":"Anna","type":"Birth Name","nick":"","citation_list":[],"note_list":[],"private":false,"date":{"dateval":[0,0,1900,false]}},
				{"first_name":"Anna","type":"Birth Name","nick":"","citation_list":[],"note_list":[],"private":false,"future":9007199254740993}
			]}`)
	}
	seed("Nan")
	const rule = "person-alternate-name-redundant"
	scope := []string{"--subject", "person:I1", "--rule", rule}
	id := findingIDs(t, base, scope...)[rule]
	repair := append(append(slices.Clone(base), "audit", "repair", id), scope...)
	preview := func() string {
		t.Helper()
		out, _, err := execute(t, "", append(repair, "--dry-run")...)
		if err != nil || !strings.Contains(out, "alternate_names") || len(mutations(fake.Requests())) != 0 {
			t.Fatal(out, err)
		}
		return reviewHashOf(t, out)
	}
	oldHash := preview()
	seed("Annie")
	if _, _, err := execute(t, "", append(repair, "--expect", oldHash)...); err == nil || len(mutations(fake.Requests())) != 0 {
		t.Fatal("a stale review was applied", err)
	}
	before := fake.Record(resource.People, "p")
	if out, _, err := execute(t, "", append(repair, "--expect", preview())...); err != nil || len(mutations(fake.Requests())) != 1 {
		t.Fatal(out, err)
	}
	after := fake.Record(resource.People, "p")
	if !reflect.DeepEqual(after["alternate_names"], before["alternate_names"].([]any)[2:]) ||
		!reflect.DeepEqual(after["primary_name"], before["primary_name"]) || after.Str("future") != before.Str("future") {
		t.Fatal("repair changed information beyond the redundant alternates", after)
	}
	if ids := findingIDs(t, base, scope...); len(ids) != 0 {
		t.Fatal("repair did not clear the finding", ids)
	}
}
