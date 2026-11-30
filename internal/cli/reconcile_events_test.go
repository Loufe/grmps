package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write/reconcile"
)

func TestReconciliationComposesCitedPrimaryBirthWithEvidence(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "events", `{"handle":"old","gramps_id":"E0","type":"Birth"}`)
	fake.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","birth_ref_index":0,"death_ref_index":-1,"event_ref_list":[{"ref":"old","role":"Primary","future":9007199254740993}],"primary_name":{"first_name":"Maria","future":"keep"},"future":"keep"}`)
	fake.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Register"}`)
	file := filepath.Join(t.TempDir(), "plan.json")
	input := `{"operations":[{"event_links":[{"input":{"role":"Primary"},"primary":"birth","to":"person:I1"}],"input":{"citation_list":["$entry"],"date":"about 1880","type":"Birth"},"key":"birth","type":"event"},{"input":{"page":"42","source_handle":"S1"},"key":"entry","to":["person:I1/primary_name.citation_list"],"type":"citation"},{"input":{"text":{"string":"Exact transcription"}},"key":"transcript","to":["event:$birth","person:I1"],"type":"note"}]}`

	if _, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", file)...); err != nil {
		t.Fatal(err)
	}
	plan, err := reconcile.Load(t.Context(), file)
	if err != nil || len(plan.Steps) != 4 || len(mutations(fake.Requests())) != 0 {
		t.Fatal("event attachments were not combined", plan, err)
	}
	out, _, err := execute(t, "", append(base, "reconcile", "apply", file, "--batch-size", "1")...)
	if err != nil || len(mutations(fake.Requests())) != 4 {
		t.Fatal("composed birth sent extra writes", out, err)
	}
	birth := fake.Record(resource.Events, plan.Results["birth"].Handle)
	person := fake.Record(resource.People, "p1")
	refs := resource.List(person["event_ref_list"])
	if person.Str("birth_ref_index") != "0" || person.Str("death_ref_index") != "-1" || len(refs) != 2 || refs[1].Str("future") != "9007199254740993" || refs[0].Str("ref") != birth.Str("handle") || person.Obj("primary_name").Str("future") != "keep" || person.Str("future") != "keep" || dates.DateText(birth.Obj("date")) != "about 1880" || birth["citation_list"].([]any)[0] != plan.Results["entry"].Handle || birth["note_list"].([]any)[0] != plan.Results["transcript"].Handle {
		t.Fatal("birth selection or evidence lost metadata", person, birth)
	}
}

func TestReconciliationSelectionPromotesAnUnknownReferenceWithItsEvidence(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "citations", `{"handle":"c1","gramps_id":"C1"}`)
	fake.SeedJSON(t, "citations", `{"handle":"c2","gramps_id":"C2"}`)
	fake.SeedJSON(t, "events", `{"handle":"e1","gramps_id":"E1","type":"Birth"}`)
	fake.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","birth_ref_index":-1,"event_ref_list":[{"ref":"e1","role":"Unknown","private":false,"citation_list":["c1"]}]}`)
	file := filepath.Join(t.TempDir(), "plan.json")
	operation := func(input string) string {
		return `{"operations":[{"type":"event","ref":"E1","event_links":[{"to":"person:I1","primary":"birth","input":` + input + `}]}]}`
	}
	if _, _, err := execute(t, operation(`{"role":"Primary","private":true}`), append(base, "reconcile", "prepare", "--input", "@-", "--output", file)...); err == nil || !strings.Contains(err.Error(), "different private") || !strings.Contains(err.Error(), "people edit-item I1") {
		t.Fatal("a conflicting field was not refused with the edit-item route", err)
	}
	if _, _, err := execute(t, operation(`{"role":"Primary","citation_list":["C2"]}`), append(base, "reconcile", "prepare", "--input", "@-", "--output", file)...); err != nil {
		t.Fatal(err)
	}
	executeImport(t, base, "reconcile", "apply", file)
	if person := fake.Record(resource.People, "p1"); person.Str("birth_ref_index") != "0" || fmt.Sprint(person["event_ref_list"]) != "[map[citation_list:[c1 c2] private:false ref:e1 role:Primary]]" {
		t.Fatal("the selected Unknown reference lost evidence or was duplicated", person)
	}
}

func TestReconciliationUpdatesEventBeforeSelectingItsPlannedType(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","birth_ref_index":-1,"event_ref_list":[]}`)
	fake.SeedJSON(t, "events", `{"handle":"e1","gramps_id":"E1","type":"Census","future":"keep"}`)
	fake.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		if r.Method == "PUT" && r.URL.Path == "/api/people/p1" {
			event := fake.Record(resource.Events, "e1")
			if event.Str("type") != "Birth" || len(event["note_list"].([]any)) != 1 {
				t.Error("subject selection ran before the planned event update")
				w.WriteHeader(http.StatusConflict)
				return
			}
		}
		next(w, r)
	})
	file := filepath.Join(t.TempDir(), "plan.json")
	input := `{"operations":[{"event_links":[{"input":{"role":"Primary"},"primary":"birth","to":"person:I1"}],"input":{"type":"Birth"},"key":"birth","ref":"E1","type":"event"},{"input":{"text":{"string":"Type corrected from source"}},"to":["event:$birth"],"type":"note"}]}`
	if _, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", file)...); err != nil {
		t.Fatal(err)
	}
	if out, _, err := execute(t, "", append(base, "reconcile", "apply", file, "--batch-size", "1")...); err != nil || len(mutations(fake.Requests())) != 3 || fake.Record(resource.People, "p1").Str("birth_ref_index") != "0" || fake.Record(resource.Events, "e1").Str("future") != "keep" {
		t.Fatal("existing event composition failed", out, err)
	}
}

func TestReconciliationSelectsBirthAndDeathOnNewPerson(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	file := filepath.Join(t.TempDir(), "plan.json")
	input := `{"operations":[{"event_links":[{"input":{"role":"Primary"},"primary":"birth","to":"person:$subject"}],"input":{"type":"Birth"},"key":"birth","type":"event"},{"event_links":[{"input":{"role":"Primary"},"primary":"death","to":"person:$subject"}],"input":{"type":"Death"},"key":"death","type":"event"},{"input":{"primary_name":{"first_name":"Maria"}},"key":"subject","type":"person"}]}`
	if _, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", file)...); err != nil {
		t.Fatal(err)
	}
	plan, err := reconcile.Load(t.Context(), file)
	if err != nil {
		t.Fatal(err)
	}
	if out, _, err := execute(t, "", append(base, "reconcile", "apply", file, "--batch-size", "1")...); err != nil || len(mutations(fake.Requests())) != 3 {
		t.Fatal("new person primary events were not combined with creation", out, err)
	}
	person := fake.Record(resource.People, plan.Results["subject"].Handle)
	if person.Str("birth_ref_index") != "0" || person.Str("death_ref_index") != "1" || len(resource.List(person["event_ref_list"])) != 2 {
		t.Fatal("new person vital event indexes were not verified", person)
	}
}

func TestReconciliationResumesLostEventCreationWithoutDuplicates(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","birth_ref_index":-1,"event_ref_list":[]}`)
	var fail atomic.Bool
	var unreadable unreadableAfterLoss
	fail.Store(true)
	fake.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		if unreadable.refuse(w, r) {
			return
		}
		if r.Method == "POST" && r.URL.Path == "/api/events/" && fail.Swap(false) {
			next(httptest.NewRecorder(), r)
			unreadable.lose(r.URL.Path)
			http.Error(w, "response lost after commit", http.StatusInternalServerError)
			return
		}
		next(w, r)
	})
	file := filepath.Join(t.TempDir(), "plan.json")
	input := `{"operations":[{"event_links":[{"input":{"role":"Primary"},"primary":"birth","to":"person:I1"}],"input":{"type":"Birth"},"key":"birth","type":"event"}]}`
	if _, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", file)...); err != nil {
		t.Fatal(err)
	}
	if out, _, err := execute(t, "", append(base, "reconcile", "apply", file, "--batch-size", "1")...); err == nil || !strings.Contains(out, `"outcome":"uncertain"`) || fake.Record(resource.People, "p1").Str("birth_ref_index") != "-1" {
		t.Fatal("uncertain event creation continued to subject selection", out, err)
	}
	start := len(fake.Requests())
	if out, _, err := execute(t, "", append(base, "reconcile", "apply", file, "--batch-size", "1")...); err != nil || len(mutations(fake.Requests()[start:])) != 1 || len(fake.Records(resource.Events)) != 1 || fake.Record(resource.People, "p1").Str("birth_ref_index") != "0" {
		t.Fatal("resume duplicated the event or missed its subject", out, err)
	}
	file = filepath.Join(t.TempDir(), "repeat.json")
	input = `{"operations":[{"type":"event","ref":"` + fake.Records(resource.Events)[0].Str("gramps_id") + `","event_links":[{"to":"person:I1","input":{"role":"Primary"},"primary":"birth"}]}]}`
	if _, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", file)...); err != nil {
		t.Fatal(err)
	}
	plan, err := reconcile.Load(t.Context(), file)
	if err != nil || len(plan.Steps) != 0 {
		t.Fatal("repeated primary selection was not a no-op", plan, err)
	}
}

func TestReconciliationRejectsInvalidPrimarySelectionsWithoutWrites(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","event_ref_list":[]}`)
	for _, input := range []string{
		`{"operations":[{"type":"source","input":{"title":"Register"},"role":"Primary"}]}`,
		`{"operations":[{"event_links":[{"input":{"role":"Primary"},"primary":"birth"}],"input":{"type":"Birth"},"type":"event"}]}`,
		`{"operations":[{"event_links":[{"input":{"role":"Primary"},"primary":"birth","to":"family:F1"}],"input":{"type":"Birth"},"type":"event"}]}`,
		`{"operations":[{"event_links":[{"input":{"role":"Primary"},"to":"note:N1"}],"input":{"type":"Birth"},"type":"event"}]}`,
		`{"operations":[{"event_links":[{"input":{"role":"Primary"},"primary":"baptism","to":"person:I1"}],"input":{"type":"Birth"},"type":"event"}]}`,
		`{"operations":[{"event_links":[{"input":{"role":"Witness"},"primary":"birth","to":"person:I1"}],"input":{"type":"Birth"},"type":"event"}]}`,
		`{"operations":[{"event_links":[{"input":{"role":"Primary"},"primary":"birth","to":"person:I1"}],"input":{"type":"Census"},"type":"event"}]}`,
	} {
		file := filepath.Join(t.TempDir(), "invalid.json")
		if _, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", file)...); err == nil || len(mutations(fake.Requests())) != 0 {
			t.Fatalf("invalid primary selection wrote: %s, %v", input, err)
		}
	}
}
