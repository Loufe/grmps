package cli

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write/reconcile"
)

func TestReconciliationComposesEvidenceAndNewSubjects(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	file := filepath.Join(t.TempDir(), "plan.json")
	input := `{"operations":[
		{"type":"citation","key":"evidence","input":{"source_handle":"$register","page":"Entry 42"},"to":["person:$subject","person:$subject/primary_name.citation_list"]},
		{"type":"citation","key":"second","input":{"source_handle":"$register","page":"Entry 43"},"to":["person:$subject/primary_name.citation_list"]},
		{"type":"note","key":"transcript","input":{"type":"Transcript","text":{"string":"Exact transcription"}},"to":["person:$subject","citation:$evidence"]},
		{"type":"person","key":"subject","input":{"primary_name":{"first_name":"Maria"}}},
		{"type":"source","key":"register","input":{"title":"Parish register"}}
	]}`
	if _, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", file)...); err != nil {
		t.Fatal(err)
	}
	plan, err := reconcile.Load(t.Context(), file)
	if err != nil || len(plan.Steps) != 5 || len(mutations(fake.Requests())) != 0 {
		t.Fatal("evidence attachments were not combined with creation", plan, err)
	}
	out, _, err := execute(t, "", append(base, "reconcile", "apply", file, "--batch-size", "1")...)
	if err != nil || !strings.Contains(out, `"completed":5`) || len(mutations(fake.Requests())) != 5 {
		t.Fatal("composed evidence sent extra writes", out, err)
	}
	person := fake.Record(resource.People, plan.Results["subject"].Handle)
	citation := fake.Record(resource.Citations, plan.Results["evidence"].Handle)
	if refs := person.Obj("primary_name")["citation_list"].([]any); len(refs) != 2 || refs[0] != citation.Str("handle") || refs[1] != plan.Results["second"].Handle {
		t.Fatal("combined name citations lost their order", refs)
	}
	if person["citation_list"].([]any)[0] != citation.Str("handle") || person["note_list"].([]any)[0] != plan.Results["transcript"].Handle || citation["note_list"].([]any)[0] != plan.Results["transcript"].Handle {
		t.Fatal("composed evidence did not verify all selected paths", person, citation)
	}
}

func TestReconciliationAttachesExistingEvidenceAndResumesLostSubjectResponse(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","primary_name":{"first_name":"Maria","future":9007199254740993},"future":"keep"}`)
	fake.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Register"}`)
	fake.SeedJSON(t, "citations", `{"handle":"c1","gramps_id":"C1","source_handle":"s1","page":"Page 1"}`)
	fake.SeedJSON(t, "notes", `{"handle":"n1","gramps_id":"N1","text":{"string":"Existing transcript"}}`)
	var fail atomic.Bool
	var unreadable unreadableAfterLoss
	fail.Store(true)
	fake.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		if unreadable.refuse(w, r) {
			return
		}
		if r.Method == "PUT" && r.URL.Path == "/api/people/p1" && fail.Swap(false) {
			next(httptest.NewRecorder(), r)
			unreadable.lose(r.URL.Path)
			http.Error(w, "response lost after commit", http.StatusInternalServerError)
			return
		}
		next(w, r)
	})
	file := filepath.Join(t.TempDir(), "plan.json")
	input := `{"operations":[
		{"type":"citation","key":"evidence","ref":"C1","input":{"page":"Page 2"},"to":["person:I1","person:I1/primary_name.citation_list"]},
		{"type":"note","key":"existing","ref":"N1","to":["person:I1"]},
		{"type":"note","key":"new_note","input":{"text":{"string":"Research note"}},"to":["person:I1"]}
	]}`
	if _, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", file)...); err != nil {
		t.Fatal(err)
	}
	failed, _, err := execute(t, "", append(base, "reconcile", "apply", file, "--batch-size", "1")...)
	var receipt resource.Object
	if err == nil || jsoninput.Decode([]byte(failed), &receipt) != nil || receipt.Str("outcome") != "uncertain" || receipt.Obj("details").Obj("next_record").Str("handle") != "p1" || receipt.Obj("details").Str("completed") != "2" {
		t.Fatal("composed failure lost evidence identities", failed, err)
	}
	saved, loadErr := reconcile.Load(t.Context(), file)
	if loadErr != nil || saved.Results["existing"].Handle != "n1" {
		t.Fatal("composed failure lost saved evidence identities", loadErr)
	}
	start := len(fake.Requests())
	out, _, err := execute(t, "", append(base, "reconcile", "apply", file, "--batch-size", "1")...)
	if err != nil || len(mutations(fake.Requests()[start:])) != 0 || len(fake.Records(resource.Notes)) != 2 || len(fake.Records(resource.Citations)) != 1 {
		t.Fatal("resume repeated a composed write", out, err)
	}
	person := fake.Record(resource.People, "p1")
	if len(person["note_list"].([]any)) != 2 || person.Str("future") != "keep" || person.Obj("primary_name").Str("future") != "9007199254740993" || fake.Record(resource.Citations, "c1").Str("page") != "Page 2" {
		t.Fatal("composed attachments lost metadata or earlier updates", person)
	}
	// A newly prepared repeat is empty: all paths and references are already linked.
	repeat := `{"operations":[{"type":"citation","ref":"C1","to":["person:I1","person:I1/primary_name.citation_list"]},{"type":"note","ref":"N1","to":["person:I1"]}]}`
	file = filepath.Join(t.TempDir(), "repeat.json")
	if _, _, err := execute(t, repeat, append(base, "reconcile", "prepare", "--input", "@-", "--output", file)...); err != nil {
		t.Fatal(err)
	}
	plan, err := reconcile.Load(t.Context(), file)
	if err != nil || len(plan.Steps) != 0 {
		t.Fatal("existing evidence attachments were not no-ops", plan, err)
	}
}

func TestReconciliationValidatesEvidenceSubjectsBeforeMutation(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	for _, input := range []string{
		`{"operations":[{"type":"source","input":{"title":"Register"},"to":["person:I1"]}]}`,
		`{"operations":[{"type":"note","input":{"text":{"string":"Transcript"}},"to":["person:I1/primary_name.note_list"]}]}`,
		`{"operations":[{"type":"citation","input":{"source_handle":"S1"},"to":["person:I1/primary_name.note_list"]}]}`,
		`{"operations":[{"type":"note","ref":"N1","to":["note:N2"]}]}`,
	} {
		if _, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", filepath.Join(t.TempDir(), "bad.json"))...); err == nil || len(fake.Requests()) != 0 {
			t.Fatalf("invalid evidence subject contacted server: %s, %v", input, err)
		}
	}
	fake.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","note_list":42}`)
	input := `{"operations":[{"type":"note","input":{"text":{"string":"Transcript"}},"to":["person:I1"]}]}`
	if _, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", filepath.Join(t.TempDir(), "bad.json"))...); err == nil || len(mutations(fake.Requests())) != 0 {
		t.Fatal("malformed stored note list was replaced", err)
	}
}
