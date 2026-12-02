package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestPersonMergeUsesTypedEndpointAndRefusesUnsupportedVitalCorrection(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"append", "already-linked", "same-handle", "lost-merge-response", "bad-readback", "interrupted-readback"} {
		t.Run(mode, func(t *testing.T) {
			fake, base := recordServer(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			token := "header." + base64.RawURLEncoding.EncodeToString([]byte(`{"tree":"fake-tree","permissions":["ViewPrivate","AddObject","EditObject","DeleteObject"]}`)) + ".signature"
			setEnv(t, "GRAMPS_TOKEN", token)
			fake.AcceptTokens(token)
			fake.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","change":1,"primary_name":{"first_name":"Person"},"birth_ref_index":-1,"death_ref_index":-1,"event_ref_list":[{"ref":"early","role":"Primary"}],"future":9007199254740993}`)
			fake.SeedJSON(t, "people", `{"handle":"p2","gramps_id":"I2","change":1,"primary_name":{"first_name":"Person"},"birth_ref_index":1,"death_ref_index":0,"event_ref_list":[{"ref":"death","role":"Primary","note_list":["n1"]},{"ref":"birth","role":"Primary","private":true,"future":{"exact":9007199254740993}}]}`)
			first, second := fake.Record(resource.People, "p1"), fake.Record(resource.People, "p2")
			if mode == "already-linked" || mode == "same-handle" {
				first["event_ref_list"] = append(first["event_ref_list"].([]any), second["event_ref_list"].([]any)...)
			}
			if mode == "same-handle" {
				first["birth_ref_index"], first["death_ref_index"] = json.Number("2"), json.Number("1")
			}
			fake.Seed(t, "people", first)
			merges := installPersonMergeFixture(t, fake, mode, second, cancel)
			preview := executeImport(t, base, "people", "merge", "I1", "I2", "--dry-run")
			vitals := resource.List(preview["vital_selections"])
			if len(vitals) != 2 || vitals[0].Str("chosen_handle") != "birth" || merges.Load() != 0 {
				t.Fatal("incorrect or mutating preview", preview)
			}
			args := append(slices.Clone(base), "people", "merge", "I1", "I2", "--expect", preview.Str("review_hash"))
			var output, diagnostics bytes.Buffer
			err := Run(ctx, "test", args, Streams{In: strings.NewReader(""), Out: &output, Err: &diagnostics}, environment(t))
			if mode == "already-linked" {
				if preview["can_apply"] != false || err == nil || merges.Load() != 0 || fake.Record(resource.People, "p2") == nil {
					t.Fatal("unsupported merge was dispatched", preview, err, output.String())
				}
				return
			}
			if merges.Load() != 1 {
				t.Fatal("merge replayed or skipped", merges.Load(), err)
			}
			if mode == "append" || mode == "same-handle" {
				stored := fake.Record(resource.People, "p1")
				if err != nil || !strings.Contains(output.String(), `"verified":true`) || stored.Str("birth_ref_index") != "2" || stored.Str("death_ref_index") != "1" {
					t.Fatal("typed merge lost vital choices", stored, err, output.String())
				}
			} else if err == nil || !strings.Contains(output.String(), `"outcome":"uncertain"`) || !strings.Contains(output.String(), `"chosen_handle":"birth"`) {
				t.Fatal("uncertain merge lost recovery evidence", err, output.String())
			}
			if mode == "bad-readback" {
				var failure resource.Object
				if err := jsoninput.Decode(output.Bytes(), &failure); err != nil {
					t.Fatal(err, output.String())
				}
				found := false
				for _, record := range resource.List(failure["affected"]) {
					if record.Str("handle") == "p2" {
						found = record.Str("outcome") == "deleted" && record["verified"] == true
					}
				}
				if !found {
					t.Fatal("failed readback lost confirmed deletion", output.String())
				}
			}
		})
	}
}

func TestEventMergeRefusesNativeVitalReselection(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"renumbered", "selected-duplicate", "reselected"} {
		t.Run(mode, func(t *testing.T) {
			fake, base := recordServer(t)
			claims := base64.RawURLEncoding.EncodeToString([]byte(`{"tree":"fake-tree","permissions":["ViewPrivate","AddObject","EditObject","DeleteObject"]}`))
			setEnv(t, "GRAMPS_TOKEN", "header."+claims+".signature")
			fake.AcceptTokens("header." + claims + ".signature")
			fake.SeedJSON(t, "events", `{"handle":"e1","gramps_id":"E1","type":"Birth","description":"Birth"}`)
			fake.SeedJSON(t, "events", `{"handle":"e2","gramps_id":"E2","type":"Birth","description":"Birth"}`)
			fake.SeedJSON(t, "events", `{"handle":"d","gramps_id":"E3","type":"Death"}`)
			fake.SeedJSON(t, "events", `{"handle":"early","gramps_id":"E4","type":"Birth"}`)
			fake.SeedJSON(t, "people", `{"handle":"p","gramps_id":"I1","primary_name":{"first_name":"Person"},"birth_ref_index":0,"death_ref_index":2,"event_ref_list":[{"ref":"e1","role":"Primary","private":true,"future":9007199254740993},{"ref":"e2","role":"Primary","private":true,"future":9007199254740993},{"ref":"d","role":"Primary"}],"future":"keep"}`)
			person := fake.Record(resource.People, "p")
			switch mode {
			case "selected-duplicate":
				person["birth_ref_index"] = json.Number("1")
			case "reselected":
				// Core would select the earlier Primary birth instead of e1.
				person["event_ref_list"] = append([]any{map[string]any{"ref": "early", "role": "Primary"}}, person["event_ref_list"].([]any)...)
				person["birth_ref_index"], person["death_ref_index"] = json.Number("2"), json.Number("3")
			}
			fake.Seed(t, "people", person)
			var merges atomic.Int32
			fake.Override("POST /api/events/e1/merge/e2", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
				merges.Add(1)
				person := fake.Record(resource.People, "p")
				refs := person["event_ref_list"].([]any)
				person["event_ref_list"] = []any{refs[0], refs[2]}
				person["birth_ref_index"], person["death_ref_index"] = json.Number("0"), json.Number("1")
				fake.Seed(t, "people", person)
				remove := httptest.NewRequest("DELETE", "/api/events/e2", nil)
				next(httptest.NewRecorder(), remove)
				testcheck.Check(t).Result(fmt.Fprint(w, `{}`))
			})
			preview := executeImport(t, base, "events", "merge", "E1", "E2", "--dry-run")
			blocked := mode == "reselected"
			if merges.Load() != 0 || preview["can_apply"] != !blocked || len(resource.List(preview["incoming"])) != 1 || blocked != strings.Contains(fmt.Sprint(preview["blockers"]), "would move person p's selected Birth reference index") {
				t.Fatal("incorrect or mutating event merge preview", preview)
			}
			// Removing the equivalent reference renumbers the later selections; a collapsed selection goes to the first Primary birth.
			shifts := map[string]string{"renumbered": "[death_ref_index 2 1]", "selected-duplicate": "[birth_ref_index 1 0] [death_ref_index 2 1]", "reselected": "[birth_ref_index 2 0] [death_ref_index 3 2]"}[mode]
			got := []string{}
			for _, shift := range resource.List(preview["vital_shifts"]) {
				if shift.Str("gramps_id") == "I1" {
					got = append(got, fmt.Sprint([]any{shift["field"], shift["from"], shift["to"]}))
				}
			}
			if strings.Join(got, " ") != shifts {
				t.Fatal("event merge preview did not predict the selection indexes", got, preview["vital_shifts"])
			}
			out, _, err := execute(t, "", append(base, "events", "merge", "E1", "E2", "--expect", preview.Str("review_hash"))...)
			if blocked {
				if err == nil || merges.Load() != 0 || fake.Record(resource.Events, "e2") == nil {
					t.Fatal("event merge that would move a vital selection was dispatched", out, err)
				}
				return
			}
			if merges.Load() != 1 || err != nil || !strings.Contains(out, `"verified":true`) {
				t.Fatal("valid renumbered vital selection rejected or retried", out, err)
			}
		})
	}
}

func TestMergeExecutionRedirectsMetadataAndReportsUncertainResponses(t *testing.T) {
	t.Parallel()
	flags := map[string][]string{
		"success-raw":      {"--result", "record"},
		"success-jq-error": {"--result", "record", "--jq", `error("stop")`, "--error-format", "json"},
	}
	for _, mode := range []string{"success", "success-raw", "success-jq-error", "rejected", "lost-response", "lost-response-text", "bad-readback"} {
		t.Run(mode, func(t *testing.T) {
			fake, base := recordServer(t)
			fake.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Register","note_list":[],"future":"keep"}`)
			fake.SeedJSON(t, "sources", `{"handle":"s2","gramps_id":"S2","title":"Register","note_list":["n1"]}`)
			fake.SeedJSON(t, "citations", `{"handle":"c1","gramps_id":"C1","source_handle":"s2","page":"42","future":9007199254740993}`)
			fake.SeedJSON(t, "notes", `{"handle":"n1","gramps_id":"N1","type":"Research","text":{"string":"entry","tags":[{"name":"link","value":"gramps://Source/handle/s2","ranges":[[0,5]]}]}}`)
			posts := installSourceMergeFixture(t, fake, strings.TrimSuffix(mode, "-text"))
			preview := executeImport(t, base, "sources", "merge", "S1", "S2", "--dry-run")
			if preview["can_apply"] != true || !strings.Contains(fmt.Sprint(preview["incoming"]), "text.tags[0].value") || posts.Load() != 0 {
				t.Fatal("bad preview", preview)
			}
			args := append(slices.Clone(base), "sources", "merge", "S1", "S2", "--expect", preview.Str("review_hash"))
			run := execute
			if mode == "lost-response-text" {
				run = executeText
			}
			out, diagnostic, err := run(t, "", append(args, flags[mode]...)...)
			if posts.Load() != 1 {
				t.Fatal("merge was retried", posts.Load())
			}
			switch mode {
			case "lost-response-text":
				if err == nil || !strings.Contains(out, "Review hash: "+preview.Str("review_hash")) || !strings.Contains(out, "Recovery (") {
					t.Fatal("failed merge lost text recovery details", out, err)
				}
			case "success-raw":
				assertRawSourceMergeRecord(t, out, err)
			case "success-jq-error":
				var failure resource.Object
				if err == nil || out != "" || jsoninput.Decode([]byte(diagnostic), &failure) != nil || failure["execution_completed"] != true || failure["verified"] != true || len(resource.List(failure["affected"])) != 4 {
					t.Fatal("raw merge lost its receipt", diagnostic, err)
				}
			case "success":
				if err != nil || !strings.Contains(out, `"verified":true`) || fake.Record(resource.Sources, "s2") != nil || fake.Record(resource.Citations, "c1").Str("source_handle") != "s1" {
					t.Fatal(out, err)
				}
			default:
				expected := "uncertain"
				if mode == "rejected" {
					expected = "unchanged"
				}
				if mode == "bad-readback" && !strings.Contains(out, `"outcome":"deleted","verified":true`) {
					t.Fatal("confirmed deletion lost from uncertain receipt", out)
				}
				if err == nil || !strings.Contains(out, `"outcome":"`+expected+`"`) {
					t.Fatal(out, err)
				}
			}
		})
	}
}

func TestMergeRefusesMoreRecordChangesThanTheLimit(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	posts := nativeMerges(t, fake, nil)
	fake.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Register","note_list":[]}`)
	fake.SeedJSON(t, "sources", `{"handle":"s2","gramps_id":"S2","title":"Register","note_list":[]}`)
	fake.SeedJSON(t, "citations", `{"handle":"c1","gramps_id":"C1","source_handle":"s2","page":"42"}`)
	// The merge never commits a citation of the survivor.
	fake.SeedJSON(t, "citations", `{"handle":"c0","gramps_id":"C0","source_handle":"s1","page":"41"}`)
	preview := executeImport(t, base, "sources", "merge", "S1", "S2", "--dry-run")
	if incoming := resource.List(preview["incoming"]); preview.Str("record_changes") != "3" || len(incoming) != 1 || incoming[0].Str("gramps_id") != "C1" {
		t.Fatal("merge preview did not count both candidates and only the citation of the removed source", preview)
	}
	args := append(slices.Clone(base), "sources", "merge", "S1", "S2", "--expect", preview.Str("review_hash"), "--max-record-changes")
	if _, _, err := execute(t, "", append(slices.Clone(args), "2")...); err == nil || !strings.Contains(err.Error(), "--max-record-changes 2") || posts.Load() != 0 {
		t.Fatal("merge over the record-change limit was sent", err, posts.Load())
	}
	if out, _, err := execute(t, "", append(args, "3")...); err != nil || posts.Load() != 1 {
		t.Fatal("merge within the record-change limit was refused", out, err)
	}
}

func TestMergeRejectsStaleReviewAndUnacceptedDiscards(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Keep"}`)
	fake.SeedJSON(t, "sources", `{"handle":"s2","gramps_id":"S2","title":"Other"}`)
	preview := executeImport(t, base, "sources", "merge", "S1", "S2", "--dry-run")
	if discarded := resource.List(preview["discarded"]); preview["can_apply"] != false || len(discarded) != 1 || discarded[0].Str("field") != "title" {
		t.Fatal(preview)
	}
	for _, args := range [][]string{{"sources", "merge", "S1", "S2"}, {"sources", "merge", "S1", "S2", "--accept-discard", "not-a-field"}, {"sources", "merge", "S1", "S1"}} {
		if _, _, err := execute(t, "", append(base, args...)...); err == nil {
			t.Fatal("unsafe merge accepted")
		}
	}
	changed := fake.Record(resource.Sources, "s2")
	changed["title"] = "Changed"
	fake.Seed(t, "sources", changed)
	if _, _, err := execute(t, "", append(base, "sources", "merge", "S1", "S2", "--expect", preview.Str("review_hash"), "--accept-discard", "title")...); err == nil {
		t.Fatal("stale review accepted")
	}
	if len(mutations(fake.Requests())) != 0 {
		t.Fatal("preflight sent a write")
	}
	current := executeImport(t, base, "sources", "merge", "S1", "S2", "--dry-run")
	args := slices.Concat(base, []string{"sources", "merge", "S1", "S2", "--expect", current.Str("review_hash")})
	if _, _, err := execute(t, "", args...); err == nil || !strings.Contains(err.Error(), "merge would discard nonempty field Title; preserve it first or explicitly supply --accept-discard title") || len(mutations(fake.Requests())) != 0 {
		t.Fatal("unaccepted discard sent", err)
	}
	fake.SeedJSON(t, "citations", `{"handle":"c","gramps_id":"C1","source_handle":"s2"}`)
	_, _, err := execute(t, "", append(args, "--accept-discard", "title")...)
	var domain *fault.Error
	if !errors.As(err, &domain) || domain.Code != fault.StaleReviewCode || len(mutations(fake.Requests())) != 0 {
		t.Fatal("new backlink after review accepted", err)
	}
}

func TestMergePreflightBlocksImplicitParentAndExternalIdentityMerges(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","primary_name":{"first_name":"A"},"attribute_list":[{"type":"FamilySearch ID","value":"TEST-123"}]}`)
	fake.SeedJSON(t, "people", `{"handle":"p2","gramps_id":"I2","primary_name":{"first_name":"B"},"attribute_list":[{"type":"FamilySearch ID","value":"ABCD-123"}]}`)
	fake.SeedJSON(t, "families", `{"handle":"f1","gramps_id":"F1","father_handle":"p1"}`)
	fake.SeedJSON(t, "families", `{"handle":"f2","gramps_id":"F2","father_handle":"p2"}`)
	for _, args := range [][]string{{"people", "merge", "I1", "I2"}, {"families", "merge", "F1", "F2"}} {
		preview := executeImport(t, base, append(args, "--dry-run")...)
		if preview["can_apply"] != false || len(preview["blockers"].([]any)) == 0 {
			t.Fatal("unsafe structural merge allowed", preview)
		}
		if _, _, err := execute(t, "", append(base, args...)...); err == nil {
			t.Fatal("blocked merge executed")
		}
	}
	if len(mutations(fake.Requests())) != 0 {
		t.Fatal("blocked merge wrote")
	}
}

func TestMergeReviewsFemaleGenderAndConflictingChildRelationships(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","gender":1,"primary_name":{"first_name":"A"}}`)
	fake.SeedJSON(t, "people", `{"handle":"p2","gramps_id":"I2","gender":0,"primary_name":{"first_name":"B"}}`)
	fake.SetMetadata(resource.Object{"database": map[string]any{"id": "fake-tree"}, "default_person": "p2", "gramps_webapi": map[string]any{"version": grampsfake.APIVersion}})
	preview := executeImport(t, base, "people", "merge", "I1", "I2", "--dry-run")
	if fmt.Sprint(preview["discarded"]) != "[map[field:gender kept:1 lost:0]]" {
		t.Fatal("female gender silently discarded", preview)
	}
	// The removed person's ID becomes an attribute, its name an alternate name and the home person the survivor.
	if carried := preview.Obj("carried"); fmt.Sprint(carried["attribute"]) != "map[type:Merged Gramps ID value:I2]" || carried["alternate_name"] != "B" || preview["home_person"] != true {
		t.Fatal("person merge preview did not predict what the survivor gains", preview)
	}
	// A name equal to one the survivor has does not join its alternate names.
	for _, handle := range []string{"p4", "p5"} {
		fake.SeedJSON(t, "people", fmt.Sprintf(`{"handle":%q,"gramps_id":"I%s","primary_name":{"first_name":"Ada","surname_list":[{"surname":"Example","primary":true}]}}`, handle, handle[1:]))
	}
	if carried := executeImport(t, base, "people", "merge", "I4", "I5", "--dry-run").Obj("carried"); carried["alternate_name"] != nil {
		t.Fatal("an equal name was predicted to join the alternate names", carried)
	}
	fake.SeedJSON(t, "people", `{"handle":"child","gramps_id":"I3","parent_family_list":["f1","f2"]}`)
	fake.SeedJSON(t, "families", `{"handle":"f1","gramps_id":"F1","child_ref_list":[{"ref":"child","frel":"Birth","mrel":"Birth"}]}`)
	fake.SeedJSON(t, "families", `{"handle":"f2","gramps_id":"F2","child_ref_list":[{"ref":"child","frel":"Adopted","mrel":"Birth"}]}`)
	preview = executeImport(t, base, "families", "merge", "F1", "F2", "--dry-run")
	if preview["can_apply"] != false || len(preview["blockers"].([]any)) == 0 {
		t.Fatal("relationship conflict not blocked", preview)
	}
	if len(mutations(fake.Requests())) != 0 {
		t.Fatal("review mutated records")
	}
}

func installPersonMergeFixture(t *testing.T, fake *grampsfake.Server, mode string, second resource.Object, cancel context.CancelFunc) *atomic.Int32 {
	t.Helper()
	var merges atomic.Int32
	fake.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		switch {
		case r.Method == "POST" && r.URL.Path == "/api/people/p1/merge/p2":
			merges.Add(1)
			stored := fake.Record(resource.People, "p1")
			stored["alternate_names"] = []any{second["primary_name"]}
			if mode != "same-handle" {
				stored["event_ref_list"] = append(stored["event_ref_list"].([]any), second["event_ref_list"].([]any)...)
				stored["birth_ref_index"], stored["death_ref_index"] = json.Number("2"), json.Number("1")
			}
			if mode == "bad-readback" {
				stored["person_ref_list"] = []any{map[string]any{"ref": "p2", "rel": "Godfather"}}
			}
			fake.Seed(t, "people", stored)
			request := httptest.NewRequest("DELETE", "/api/people/p2", nil)
			next(httptest.NewRecorder(), request)
			if mode == "lost-merge-response" {
				http.Error(w, "lost", 500)
				return
			}
			if _, err := fmt.Fprint(w, `{}`); err != nil {
				t.Error(err)
			}
		case r.Method == "POST" && r.URL.Path == "/api/transactions/":
			t.Error("merge used forbidden corrective transaction")
			w.WriteHeader(500)
		case mode == "interrupted-readback" && merges.Load() != 0 && r.Method == "GET" && r.URL.Path == "/api/people/p1":
			cancel()
		default:
			next(w, r)
		}
	})
	return &merges
}

func installSourceMergeFixture(t *testing.T, fake *grampsfake.Server, mode string) *atomic.Int32 {
	t.Helper()
	var posts atomic.Int32
	fake.Override("POST /api/sources/s1/merge/s2", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		posts.Add(1)
		if mode == "rejected" {
			http.Error(w, "rejected", http.StatusForbidden)
			return
		}
		survivor := fake.Record(resource.Sources, "s1")
		survivor["note_list"] = []any{"n1"}
		fake.Seed(t, "sources", survivor)
		for _, kind := range []resource.Type{resource.Citations, resource.Notes} {
			for _, record := range fake.Records(kind) {
				if mode == "bad-readback" && kind == resource.Citations {
					continue
				}
				resource.RedirectReferences(record, resource.Sources, "s2", "s1")
				fake.Seed(t, kind.Name, record)
			}
		}
		remove := httptest.NewRequest("DELETE", "/api/sources/s2", nil)
		next(httptest.NewRecorder(), remove)
		if mode == "lost-response" {
			http.Error(w, "lost", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if _, err := fmt.Fprint(w, `{}`); err != nil {
			t.Error(err)
		}
	})
	return &posts
}

func assertRawSourceMergeRecord(t *testing.T, out string, err error) {
	t.Helper()
	var stored resource.Object
	if err != nil || jsoninput.Decode([]byte(out), &stored) != nil || stored.Str("handle") != "s1" || stored.Str("future") != "keep" || stored["outcome"] != nil {
		t.Fatal("raw merge lost its record", out, err)
	}
}

func TestMergePreviewNamesReferencedRecordsByID(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "places", `{"handle":"pl1","gramps_id":"P1","name":{"value":"Example town"}}`)
	fake.SeedJSON(t, "places", `{"handle":"pl2","gramps_id":"P2","name":{"value":"Other town"}}`)
	fake.SeedJSON(t, "notes", `{"handle":"n1","gramps_id":"N1","text":{"string":"Kept"}}`)
	fake.SeedJSON(t, "notes", `{"handle":"n2","gramps_id":"N2","text":{"string":"Carried"}}`)
	fake.SeedJSON(t, "tags", `{"handle":"t1","name":"Checked"}`)
	fake.SeedJSON(t, "events", `{"handle":"e1","gramps_id":"E1","type":"Residence","place":"pl1","note_list":["n1"]}`)
	fake.SeedJSON(t, "events", `{"handle":"e2","gramps_id":"E2","type":"Residence","place":"pl2","note_list":["n1","n2","gone"],"tag_list":["t1"],"attribute_list":[{"type":"Age","value":"30"}]}`)
	preview := executeImport(t, base, "events", "merge", "E1", "E2", "--dry-run")
	// The place is the survivor's, so the other's is lost; its notes the survivor lacks, its tag and its attributes join the survivor.
	if fmt.Sprint(preview["discarded"]) != "[map[field:place kept:pl1 kept_id:P1 lost:pl2 lost_id:P2]]" {
		t.Fatal(preview["discarded"])
	}
	if carried := preview.Obj("carried"); fmt.Sprint(carried["records"]) != "[map[field:note_list gramps_id:N2 handle:n2 type:note] map[field:note_list handle:gone type:note] map[field:tag_list handle:t1 name:Checked type:tag]]" || fmt.Sprint(carried["lists"]) != "[attribute_list]" {
		t.Fatal(preview["carried"])
	}
	// An absent reference, such as a family's missing parent, names no record.
	fake.SeedJSON(t, "events", `{"handle":"e3","gramps_id":"E3","type":"Residence","place":"","note_list":["n1"]}`)
	preview = executeImport(t, base, "events", "merge", "E3", "E2", "--dry-run")
	if discarded := resource.List(preview["discarded"]); len(discarded) != 1 || discarded[0]["kept_id"] != nil || discarded[0]["lost_id"] != "P2" {
		t.Fatal(preview["discarded"])
	}
	preview = executeImport(t, base, "places", "merge", "P1", "P2", "--dry-run")
	if preview.Obj("carried")["alternate_name"] != "Other town" {
		t.Fatal("place merge preview did not move the other name to the alternate names", preview)
	}
	if len(mutations(fake.Requests())) != 0 {
		t.Fatal("preview sent a write")
	}
}

func TestMergePreviewReportsSurvivorValuesTheMergeReplaces(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name, kind, survivor, other, want string
	}{
		{"a private other makes the survivor private", "notes", `"private":false,"text":{"string":"Same"}`, `"private":true,"text":{"string":"Same"}`, "[map[field:private from:false to:true]]"},
		{"an Unknown family takes the other's type", "families", `"type":"Unknown"`, `"type":"Married"`, "[map[field:type from:Unknown to:Married]]"},
		{"a citation takes the confidence further from Normal", "citations", `"confidence":2`, `"confidence":4`, "[map[field:confidence from:2 to:4]]"},
		{"a merge that keeps these values reports none", "citations", `"confidence":1,"private":true`, `"confidence":3,"private":false`, "[]"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			fake, base := recordServer(t)
			fake.SeedJSON(t, test.kind, `{"handle":"r1","gramps_id":"X1",`+test.survivor+`}`)
			fake.SeedJSON(t, test.kind, `{"handle":"r2","gramps_id":"X2",`+test.other+`}`)
			preview := executeImport(t, base, test.kind, "merge", "X1", "X2", "--dry-run")
			if fmt.Sprint(preview["changed"]) != test.want || len(resource.List(preview["discarded"])) != 0 {
				t.Fatal(preview["changed"], preview["discarded"])
			}
		})
	}
}
