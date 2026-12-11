package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write/reconcile"
)

func TestReconciliationOrdersForwardReferencesAndCombinedCreates(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	file := filepath.Join(t.TempDir(), "plan.json")
	input := `{"operations":[
		{"type":"citation","key":"entry","input":{"source_handle":"$register","page":"Entry 42"}},
		{"type":"source","key":"register","input":{"title":"$literal_title"}},
		{"type":"source","ref":"$register","input":{"author":"Parish clerk"}},
		{"type":"source","ref":"$register","input":{"note_list":["$transcript"]}},
		{"type":"note","key":"transcript","input":{"type":"Transcript","text":{"string":"Exact transcription"}}}
	]}`
	out, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", file)...)
	if err != nil || len(mutations(fake.Requests())) != 0 {
		t.Fatalf("forward-reference preparation: %s, %v", out, err)
	}
	plan, err := reconcile.Load(t.Context(), file)
	if err != nil || len(plan.Steps) != 3 || plan.Steps[0].Type != resource.Notes || plan.Steps[1].Type != resource.Sources || plan.Steps[2].Type != resource.Citations || plan.Steps[1].After.Str("author") != "Parish clerk" || plan.Steps[1].After.Str("title") != "$literal_title" {
		t.Fatalf("combined snapshots were written before their dependencies: %+v, %v", plan, err)
	}
	var preview resource.Object
	if jsoninput.Decode([]byte(out), &preview) != nil || preview.Obj("results").Obj("register").Str("handle") != plan.Results["register"].Handle {
		t.Fatal("preview omitted stable result handles", out)
	}
	out, _, err = execute(t, "", append(base, "reconcile", "apply", file, "--batch-size", "1")...)
	var result resource.Object
	if err != nil || jsoninput.Decode([]byte(out), &result) != nil || result.Obj("result").Str("completed") != "3" || len(mutations(fake.Requests())) != 3 {
		t.Fatalf("combined creates sent duplicate writes: %s, %v", out, err)
	}
	for key, expected := range plan.Results {
		actual := result.Obj("result").Obj("results").Obj(key)
		if actual.Str("handle") != expected.Handle || actual.Str("gramps_id") == "" {
			t.Fatalf("result identity changed or omitted its assigned ID: %s: %v", key, actual)
		}
	}
	saved, err := reconcile.Load(t.Context(), file)
	if err != nil || saved.Results["register"].GrampsID == "" {
		t.Fatal("verified result IDs were not saved", err)
	}
	start := len(fake.Requests())
	out, _, err = execute(t, "", append(base, "reconcile", "apply", file, "--batch-size", "1")...)
	if err != nil || !strings.Contains(out, `"outcome":"unchanged"`) || len(mutations(fake.Requests()[start:])) != 0 {
		t.Fatal("combined plan duplicated creations on resume", out, err)
	}
}

func TestReconciliationPrepareReportsDependencyErrors(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	file := filepath.Join(t.TempDir(), "bad.json")
	input := `{"operations":[{"type":"citation","input":{"source_handle":"$missing"}}]}`
	_, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", file)...)
	if err == nil || !strings.Contains(err.Error(), "missing") || len(fake.Requests()) != 0 {
		t.Fatalf("invalid dependencies contacted the server or lost the diagnostic: %v", err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("failed preparation published a plan: %v", err)
	}
}

func TestReconciliationCombinesListAppendsWithStoredMetadata(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Register","note_list":["n0"],"future":"keep"}`)
	for _, handle := range []string{"n0", "n1", "n2"} {
		fake.Seed(t, "notes", resource.Object{"handle": handle, "text": map[string]any{"string": handle}})
	}
	file := filepath.Join(t.TempDir(), "plan.json")
	input := `{"operations":[{"type":"source","ref":"S1","input":{"note_list":["n0","n1"]}},{"type":"source","ref":"S1","input":{"note_list":["n0","n1","n2"]}}]}`
	if _, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", file)...); err != nil {
		t.Fatal(err)
	}
	plan, err := reconcile.Load(t.Context(), file)
	if err != nil || len(plan.Steps) != 1 || len(plan.Steps[0].After["note_list"].([]any)) != 3 {
		t.Fatal("compatible appends did not combine", plan, err)
	}
	intervening := fake.Record(resource.Sources, "s1")
	intervening["future"] = "another edit"
	fake.Seed(t, "sources", intervening)
	if _, _, err := execute(t, "", append(base, "reconcile", "apply", file, "--batch-size", "1")...); err == nil || len(mutations(fake.Requests())) != 0 {
		t.Fatal("combined update skipped the original snapshot conflict check", err)
	}
}

func TestReconciliationAppliesPatchAndSavedListsTogether(t *testing.T) {
	t.Parallel()
	_, base := recordServer(t)
	file := filepath.Join(t.TempDir(), "plan.json")
	input := `{"operations":[
		{"type":"person","input":{"note_list":["$note"]},
		 "names":[{"input":{"first_name":"Alternate"}},{"primary":true,"input":{"first_name":"Primary","note_list":["$note"]}}],
		 "urls":[{"path":"https://example.org/profile"}],
		 "person_refs":[{"ref":"$witness","rel":"Witness"}]},
		{"type":"person","key":"witness","input":{"primary_name":{"first_name":"Witness"}}},
		{"type":"note","key":"note","input":{"text":{"string":"Evidence"}}}
	]}`
	if _, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", file)...); err != nil {
		t.Fatal(err)
	}
	plan, err := reconcile.Load(t.Context(), file)
	if err != nil || len(plan.Steps) != 3 || plan.Steps[2].Type != resource.People {
		t.Fatal("expected the referenced records before the person", plan, err)
	}
	person := plan.Steps[2].After
	if refs := resource.List(person["person_ref_list"]); len(refs) != 1 || refs[0].Str("ref") != plan.Results["witness"].Handle {
		t.Fatal("unresolved witness", person)
	}
	primary := person.Obj("primary_name")
	alternates, urls := resource.List(person["alternate_names"]), resource.List(person["urls"])
	if primary.Str("first_name") != "Primary" || len(alternates) != 1 || alternates[0].Str("first_name") != "Alternate" || len(urls) != 1 || urls[0].Str("path") != "https://example.org/profile" {
		t.Fatal("saved lists lost their order or content", person)
	}
	for _, owner := range []resource.Object{person, primary} {
		notes, _, err := owner.ArrayField("note_list")
		if err != nil || len(notes) != 1 || notes[0] != plan.Results["note"].Handle {
			t.Fatal("unresolved note on person or name", owner, err)
		}
	}
}

func TestReconciliationCombinesOnlyOrderPreservingInsertions(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","primary_name":{"first_name":"Example"},"urls":[]}`)
	const a = `{"path":"https://example.org/a"}`
	const b = `{"path":"https://example.org/b"}`
	const c = `{"path":"https://example.org/c"}`
	edit := func(urls ...string) string {
		return `{"type":"person","ref":"I1","input":{"urls":[` + strings.Join(urls, ",") + `]}}`
	}
	for _, tc := range []struct {
		name, next string
		conflict   bool
	}{
		{"insert", edit(a, c, b, a), false},
		{"drop duplicate", edit(a, b, c), true},
		{"reorder", edit(b, a, a), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "plan.json")
			input := `{"operations":[` + edit(a, b, a) + "," + tc.next + `]}`
			_, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", file)...)
			if tc.conflict {
				if err == nil || !strings.Contains(err.Error(), "incompatible planned changes") {
					t.Fatalf("expected list conflict, got %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}
