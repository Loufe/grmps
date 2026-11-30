package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/importplan"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestImportSupportingCandidatesExposeContextAndRequireReviewedCreation(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"owner","primary_name":{"first_name":"Alice","surname_list":[{"surname":"Example"}]},"attribute_list":[{"type":"Ancestry ID","value":"100:1030:200"}],"birth_ref_index":-1,"event_ref_list":[{"ref":"birth","role":"Witness","citation_list":["citation"],"private":true,"future":9007199254740993}]}`)
	fake.SeedJSON(t, "places", `{"handle":"parent","title":"Native county"}`)
	fake.SeedJSON(t, "places", `{"handle":"town","gramps_id":"P1","title":"Example town","placeref_list":[{"ref":"parent","date":{"text":"Historic county"}}],"unknown":9007199254740993}`)
	fake.SeedJSON(t, "places", `{"handle":"same-name","gramps_id":"P2","title":"Example town","placeref_list":[]}`)
	fake.SeedJSON(t, "sources", `{"handle":"register","title":"Example register","author":"Example archive","pubinfo":"Published 1850","unknown":9007199254740993}`)
	fake.SeedJSON(t, "sources", `{"handle":"other-author","title":"Example register","author":"Unrelated publisher"}`)
	fake.SeedJSON(t, "citations", `{"handle":"citation","source_handle":"register","page":"42","date":{"dateval":[0,0,1880,false]}}`)
	fake.SeedJSON(t, "events", `{"handle":"birth","type":"Birth","place":"town","date":{"dateval":[0,0,1879,false]},"citation_list":["citation"],"description":"Competing birth evidence","unknown":9007199254740993}`)
	fake.SeedJSON(t, "events", `{"handle":"generic","type":"Birth","date":{"dateval":[0,0,1930,false]},"description":"Unrelated"}`)
	branch, _ := importFixture(t)
	path := filepath.Join(t.TempDir(), "mapping.json")
	start := len(fake.Requests())
	report := executeImport(t, base, "import", "match", branch, "--create-unmatched", "--output", path)
	if report["ready"] != false {
		t.Fatal("unreviewed candidates reported ready", report)
	}
	mapping, err := importplan.LoadMapping(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for i := range mapping.Records {
		match := &mapping.Records[i]
		if len(match.SupportingCandidates) == 0 {
			continue
		}
		counts[string(match.Kind)] = len(match.SupportingCandidates)
		for _, candidate := range match.SupportingCandidates {
			if len(resource.List(candidate.Context["owners"])) == 0 && match.Kind != "place" {
				t.Fatal("ownership context missing", candidate)
			}
			if candidate.Handle == "generic" || candidate.Handle == "other-author" {
				t.Fatal("generic label or conflicting author matched", candidate)
			}
			if candidate.Handle == "birth" {
				owners := resource.List(candidate.Context["owners"])
				if owners[0].Obj("record").Str("handle") != "owner" || resource.List(owners[0].Obj("record")["event_ref_list"])[0].Str("future") != "9007199254740993" {
					t.Fatal("native reference evidence was flattened", candidate)
				}
				if len(resource.List(candidate.Context["locations"])) != 1 || candidate.Record.Str("unknown") != "9007199254740993" {
					t.Fatal("location or exact metadata lost", candidate)
				}
			}
		}
	}
	if counts["source"] != 1 || counts["place"] != 2 || counts["event"] != 1 {
		t.Fatal("candidate discovery incorrect", counts)
	}
	preview := importReview(t, base, "import", "prepare", branch, "--mapping", path, "--dry-run")
	if len(preview.Obj("supporting_candidates")) != 3 || len(mutations(fake.Requests()[start:])) != 0 {
		t.Fatal("preview omitted candidates or wrote records", preview)
	}
	for i := range mapping.Records {
		if len(mapping.Records[i].SupportingCandidates) > 0 {
			mapping.Records[i].SupportingChoice = "create"
		}
	}
	if err := os.WriteFile(path, mustJSON(t, mapping), 0600); err != nil {
		t.Fatal(err)
	}
	executeImport(t, base, "import", "prepare", branch, "--mapping", path, "--dry-run")
	for i := range mapping.Records {
		if mapping.Records[i].Source == "place:8" {
			mapping.Records[i].Action, mapping.Records[i].Ref, mapping.Records[i].SupportingChoice = "existing", "town", ""
		}
	}
	testcheck.Require(t).Error(os.WriteFile(path, mustJSON(t, mapping), 0600))
	fake.SeedJSON(t, "places", `{"handle":"town","title":"Changed place","placeref_list":[]}`)
	_, _, err = execute(t, "", append(base, "import", "prepare", branch, "--mapping", path, "--dry-run")...)
	if err == nil || !strings.Contains(err.Error(), "changed after matching") {
		t.Fatal("reviewed candidate snapshot not guarded", err)
	}
}

func TestSupportingEventCandidatesAppearAfterPersonResolution(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"person","primary_name":{"first_name":"Alice","surname_list":[{"surname":"Example"}]},"birth_ref_index":0,"event_ref_list":[{"ref":"event","role":"Primary"}]}`)
	fake.SeedJSON(t, "events", `{"handle":"event","type":"Birth","date":{"dateval":[0,0,1879,false]}}`)
	fake.SeedJSON(t, "events", `{"handle":"described","type":"Birth","date":{"dateval":[0,0,1930,false]},"description":"Birth details"}`)
	branch, _ := importFixture(t)
	path := filepath.Join(t.TempDir(), "mapping.json")
	executeImport(t, base, "import", "match", branch, "--create-unmatched", "--output", path)
	mapping, err := importplan.LoadMapping(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	for i := range mapping.Records {
		if mapping.Records[i].Source == "person:1" {
			mapping.Records[i].Action, mapping.Records[i].Ref = "existing", "person"
		}
	}
	testcheck.Require(t).Error(os.WriteFile(path, mustJSON(t, mapping), 0600))
	report := importReview(t, base, "import", "prepare", branch, "--mapping", path, "--dry-run")
	candidates := resource.List(report.Obj("supporting_candidates")["event:7"])
	if len(candidates) != 2 || candidates[1].Str("handle") != "event" {
		t.Fatal("resolved owner did not reveal existing event", report)
	}
	if candidates[0].Str("handle") != "described" || fmt.Sprint(candidates[0]["reasons"]) != "[label agrees; identity requires review description agrees]" {
		t.Fatal("agreeing description did not reveal existing event", candidates[0])
	}
}

func TestSupportingCandidatesReadCatalogsOnceAndBatchCandidateContext(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	for i := range 70 {
		fake.SeedJSON(t, "sources", fmt.Sprintf(`{"handle":"register-%d","title":"Example register","author":"Example archive"}`, i))
		fake.SeedJSON(t, "citations", fmt.Sprintf(`{"handle":"citation-%d","source_handle":"register-%d"}`, i, i))
		fake.SeedJSON(t, "places", fmt.Sprintf(`{"handle":"county-%d","title":"County %d"}`, i, i))
		fake.SeedJSON(t, "places", fmt.Sprintf(`{"handle":"town-%d","title":"Example town","placeref_list":[{"ref":"county-%d"}]}`, i, i))
		fake.SeedJSON(t, "events", fmt.Sprintf(`{"handle":"birth-%d","type":"Birth","place":"town-%d","date":{"dateval":[0,0,1880,false]},"citation_list":["citation-%d"]}`, i, i, i))
		fake.SeedJSON(t, "people", fmt.Sprintf(`{"handle":"witness-%d","event_ref_list":[{"ref":"birth-%d","role":"Witness"}]}`, i, i))
	}
	branch, _ := importFixture(t)
	path := filepath.Join(t.TempDir(), "mapping.json")
	start := len(fake.Requests())
	executeImport(t, base, "import", "match", branch, "--create-unmatched", "--output", path)
	matching := fake.Requests()[start:]
	start = len(fake.Requests())
	importReview(t, base, "import", "prepare", branch, "--mapping", path, "--dry-run")
	preparing := fake.Requests()[start:]
	mapping, err := importplan.LoadMapping(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, match := range mapping.Records {
		counts[match.Source] = len(match.SupportingCandidates)
		for _, candidate := range match.SupportingCandidates {
			if match.Source != "place:8" || candidate.Handle != "town-3" {
				continue
			}
			locations, owners := resource.List(candidate.Context["locations"]), resource.List(candidate.Context["owners"])
			if len(locations) != 1 || locations[0].Str("handle") != "county-3" || len(owners) != 2 || owners[0].Str("handle") != "birth-3" || owners[1].Str("handle") != "witness-3" {
				t.Fatal("candidate context lost", candidate.Context)
			}
		}
	}
	if counts["source:20"] != 70 || counts["place:8"] != 70 || counts["event:7"] != 70 {
		t.Fatal("candidate discovery incorrect", counts)
	}
	// Each command reads each catalog once. Candidates, owners and locations
	// are read per type and depth in batches of at most 64 handles: candidates
	// with backlinks (2 each for sources, places and events), witnesses (2),
	// citations with backlinks (2) and counties (2).
	for name, requests := range map[string][]grampsfake.Request{"match": matching, "prepare": preparing} {
		catalogs := map[string]int{}
		batches := 0
		for _, request := range requests {
			if request.Method != "GET" || !strings.HasSuffix(request.Path, "/") && request.Path != "/api/users/-/" {
				t.Fatal(name, "read a single record", request)
			}
			if request.Query.Get("keys") != "" {
				catalogs[request.Path]++
			}
			if handles := request.Query.Get("handles"); handles != "" {
				batches++
				if len(strings.Split(handles, ",")) > 64 {
					t.Fatal(name, "batch exceeded 64 handles", request)
				}
			}
		}
		for _, catalog := range []string{"/api/sources/", "/api/places/", "/api/events/"} {
			if catalogs[catalog] != 1 {
				t.Fatal(name, "catalog not read exactly once", catalog, catalogs)
			}
		}
		if batches != 12 {
			t.Fatal(name, "candidate context not batched", batches)
		}
	}
}
