package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/importplan"
)

func TestFuzzyOnlyCandidateBlocksCreationForSelectedAndBoundaryPeople(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"typo","primary_name":{"first_name":"Alcie","surname_list":[{"surname":"Example"}]}}`)
	fake.SeedJSON(t, "people", `{"handle":"parent","primary_name":{"first_name":"Ptarick","surname_list":[{"surname":"Example"}]}}`)
	branch, bundle := importFixture(t, `UPDATE NameTable SET Given='Patrick' WHERE OwnerID=2;`)
	snapshot, err := bundle.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	bundle, err = snapshot.Extract(t.Context(), collection.Selection{People: []string{"person:1"}, MaxPeople: 100})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(bundle)
	if err := os.WriteFile(branch, data, 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "matches.json")
	executeImport(t, base, "import", "match", branch, "--create-unmatched", "--output", path)
	mapping, err := importplan.LoadMapping(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, record := range mapping.Records {
		if record.Source != "person:1" && record.Source != "person:2" {
			continue
		}
		found++
		if record.Action != "unresolved" || len(record.Candidates) != 1 || record.Candidates[0].NameSimilarity >= 1 || record.Boundary != (record.Source == "person:2") {
			t.Fatal("fuzzy-only suggestion auto-approved or boundary names lost", record)
		}
	}
	if found != 2 {
		t.Fatal("selected/boundary person missing")
	}
}

func TestSameSurnameCloseBirthBlocksCreation(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"close","gramps_id":"I1","primary_name":{"first_name":"Wilhelmina","surname_list":[{"prefix":"","surname":"Example"}]},"birth_ref_index":0,"event_ref_list":[{"ref":"close-birth"}]}`)
	fake.SeedJSON(t, "people", `{"handle":"distant","gramps_id":"I2","primary_name":{"first_name":"Zed","surname_list":[{"surname":"Example"}]},"birth_ref_index":0,"event_ref_list":[{"ref":"distant-birth"}]}`)
	fake.SeedJSON(t, "people", `{"handle":"other","gramps_id":"I3","primary_name":{"first_name":"Wilhelmina","surname_list":[{"surname":"Other"}]},"birth_ref_index":0,"event_ref_list":[{"ref":"other-birth"}]}`)
	fake.SeedJSON(t, "events", `{"handle":"close-birth","type":"Birth","date":{"dateval":[0,0,1882,false]}}`)
	fake.SeedJSON(t, "events", `{"handle":"distant-birth","type":"Birth","date":{"dateval":[0,0,1883,false]}}`)
	fake.SeedJSON(t, "events", `{"handle":"other-birth","type":"Birth","date":{"dateval":[0,0,1880,false]}}`)
	branch, _ := importFixture(t)
	path := filepath.Join(t.TempDir(), "matches.json")
	start := len(fake.Requests())
	executeImport(t, base, "import", "match", branch, "--create-unmatched", "--output", path)
	mapping, err := importplan.LoadMapping(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, record := range mapping.Records {
		if record.Source != "person:1" {
			continue
		}
		found = true
		if record.Action != "unresolved" || len(record.Candidates) != 1 {
			t.Fatal("same-surname person born nearby did not block creation", record)
		}
		candidate := record.Candidates[0]
		if candidate.Handle != "close" || candidate.Birth != "1882" || !slices.Equal(candidate.Reasons, []string{"surname agrees", "birth year close (2 apart)"}) || candidate.NameSimilarity != 0 || candidate.MatchedName != "Wilhelmina Example" {
			t.Fatal("surname/birth candidate unexplained", candidate)
		}
	}
	if !found {
		t.Fatal("selected person missing")
	}
	// Supporting-event matching may read other births; the surname pass reads
	// only same-surname births, once, and enrichment reuses them.
	reads := 0
	for _, request := range fake.Requests()[start:] {
		handles := request.Query.Get("handles")
		if request.Path == "/api/events/" && request.Query.Get("keys") == "" && (strings.Contains(handles, "close-birth") || strings.Contains(handles, "distant-birth")) {
			reads++
			if handles != "close-birth,distant-birth" {
				t.Fatal("births read beyond same-surname people", request)
			}
		}
	}
	if reads != 1 {
		t.Fatal("same-surname births not read once", reads)
	}
}

func TestResemblanceCandidatesRequireReviewAndFetchOnlyTheirDetails(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"exact","primary_name":{"first_name":"Alice","surname_list":[{"surname":"Example"}]}}`)
	fake.SeedJSON(t, "people", `{"handle":"typo","primary_name":{"first_name":"Alcie","surname_list":[{"surname":"Example"}]},"birth_ref_index":0,"event_ref_list":[{"ref":"typo-birth"}]}`)
	fake.SeedJSON(t, "people", `{"handle":"unrelated","primary_name":{"first_name":"Robert","surname_list":[{"surname":"Example"}]},"birth_ref_index":0,"event_ref_list":[{"ref":"unrelated-birth"}]}`)
	fake.SeedJSON(t, "events", `{"handle":"typo-birth","type":"Birth","date":{"dateval":[0,0,1900,false]}}`)
	fake.SeedJSON(t, "events", `{"handle":"unrelated-birth","type":"Birth","date":{"dateval":[0,0,1880,false]}}`)
	branch, _ := importFixture(t)
	path := filepath.Join(t.TempDir(), "matches.json")
	start := len(fake.Requests())
	executeImport(t, base, "import", "match", branch, "--create-unmatched", "--output", path)
	mapping, err := importplan.LoadMapping(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, record := range mapping.Records {
		if record.Source != "person:1" {
			continue
		}
		found = true
		if record.Action != "unresolved" || len(record.Candidates) != 2 {
			t.Fatal("resemblance approved creation or lost candidates", record)
		}
		exact, typo := record.Candidates[0], record.Candidates[1]
		if exact.Handle != "exact" || exact.NameSimilarity != 1 || typo.Handle != "typo" || typo.NameSimilarity < .88 || typo.NameSimilarity >= 1 || typo.MatchedSourceName != "Alice Example" || typo.MatchedName != "Alcie Example" || typo.Birth != "1900" {
			t.Fatal("candidate ranking, comparison or conflicting date lost", record.Candidates)
		}
	}
	if !found {
		t.Fatal("selected person missing")
	}
	for _, request := range fake.Requests()[start:] {
		if request.Path == "/api/events/" && request.Query.Get("keys") == "" && request.Query.Get("handles") != "typo-birth" && request.Query.Get("handles") != "unrelated-birth" {
			t.Fatal("unrelated person's details read", request)
		}
	}
	if len(mutations(fake.Requests()[start:])) != 0 {
		t.Fatal("matching wrote to Gramps")
	}
	if _, _, err := execute(t, "", append(base, "import", "prepare", branch, "--mapping", path, "--output", filepath.Join(t.TempDir(), "plan.json"))...); err == nil {
		t.Fatal("unreviewed resemblance accepted for preparation")
	}
}

func TestImportReadsOnlyCandidateVitalsAndKeepsRankingAndRelatives(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"alice","gramps_id":"I1","primary_name":{"first_name":"Alice","surname_list":[{"surname":"Example"}]},"birth_ref_index":0,"death_ref_index":-1,"event_ref_list":[{"ref":"birth","role":"Primary"}]}`)
	fake.SeedJSON(t, "people", `{"handle":"alias","gramps_id":"I2","primary_name":{"first_name":"Mary"},"alternate_names":[{"first_name":"Alice","surname_list":[{"surname":"Example"}]}]}`)
	fake.SeedJSON(t, "people", `{"handle":"dad","gramps_id":"I3","primary_name":{"first_name":"Dad"},"birth_ref_index":0,"event_ref_list":[{"ref":"unrelated","role":"Primary"}]}`)
	fake.SeedJSON(t, "events", `{"handle":"birth","gramps_id":"E1","type":"Birth","place":"town","date":{"dateval":[0,0,1880,false]}}`)
	fake.SeedJSON(t, "events", `{"handle":"unrelated","gramps_id":"E2","type":"Birth","place":"unrelated-town","date":{"dateval":[0,0,1850,false]}}`)
	fake.SeedJSON(t, "places", `{"handle":"town","gramps_id":"P1","title":"Example town"}`)
	fake.SeedJSON(t, "places", `{"handle":"unrelated-town","gramps_id":"P2","title":"Elsewhere"}`)
	fake.SeedJSON(t, "families", `{"handle":"family","father_handle":"dad","child_ref_list":[{"ref":"alice"}]}`)
	branch, _ := importFixture(t)
	path := filepath.Join(t.TempDir(), "matches.json")
	start := len(fake.Requests())
	executeImport(t, base, "import", "match", branch, "--output", path)
	m, err := importplan.LoadMapping(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, record := range m.Records {
		if record.Source != "person:1" {
			continue
		}
		found = true
		if len(record.Candidates) != 2 || record.Candidates[0].Handle != "alice" || !slices.Equal(record.Candidates[0].Reasons, []string{"name agrees", "place agrees", "birth year agrees"}) || !slices.Equal(record.Candidates[0].Relatives, []string{"Dad"}) || record.Candidates[1].Handle != "alias" {
			t.Fatal("candidate evidence changed", record.Candidates)
		}
	}
	if !found {
		t.Fatal("person missing")
	}
	eventReads, placeReads, familyReads := 0, 0, 0
	for _, request := range fake.Requests()[start:] {
		switch request.Path {
		case "/api/events/":
			if request.Query.Get("keys") != "" {
				continue
			}
			eventReads++
			if request.Query.Get("handles") != "birth" {
				t.Fatal("unrelated events read", request)
			}
		case "/api/places/":
			if request.Query.Get("keys") != "" {
				continue
			}
			placeReads++
			if request.Query.Get("handles") != "town" {
				t.Fatal("unrelated places read", request)
			}
		case "/api/families/":
			familyReads++
			if request.Query.Get("keys") != "" || request.Query.Get("handles") != "family" {
				t.Fatal("unrelated families read or native snapshots projected", request)
			}
		}
	}
	if eventReads < 1 || placeReads < 1 || familyReads != 1 {
		t.Fatal("detail reads were not batched", fake.Requests()[start:])
	}
}

func TestExternalIdentityMatchesInspectFamilyEndpointsWithoutCandidateVitals(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	for _, row := range []string{
		`{"handle":"a","primary_name":{"first_name":"Corrected Alice"},"attribute_list":[{"type":"Ancestry ID","value":"100:1030:200"}]}`,
		`{"handle":"b","primary_name":{"first_name":"Corrected Pat"},"attribute_list":[{"type":"Ancestry ID","value":"101:1030:200"}]}`,
		`{"handle":"c","primary_name":{"first_name":"Corrected Jo"},"attribute_list":[{"type":"Ancestry ID","value":"102:1030:200"}]}`,
	} {
		fake.SeedJSON(t, "people", row)
	}
	branch, _ := importFixture(t)
	start := len(fake.Requests())
	executeImport(t, base, "import", "match", branch, "--output", filepath.Join(t.TempDir(), "matches.json"))
	for _, request := range fake.Requests()[start:] {
		if (request.Path == "/api/events/" || request.Path == "/api/places/") && request.Query.Get("keys") == "" {
			t.Fatal("ID-only match fetched unrelated candidate details", request)
		}
		if request.Path == "/api/families/" && request.Query.Get("keys") != "handle,gramps_id,father_handle,mother_handle,child_ref_list,type" {
			t.Fatal("family review fetched unrelated details", request)
		}
	}
}

func TestPersonCandidatesWeighSexAndVitalYears(t *testing.T) {
	t.Parallel()
	for _, show := range []bool{false, true} {
		t.Run(fmt.Sprint(show), func(t *testing.T) {
			fake, base := recordServer(t)
			for _, row := range []string{
				`{"handle":"near","gender":0,"primary_name":{"first_name":"Alice","surname_list":[{"surname":"Example"}]},"birth_ref_index":0,"event_ref_list":[{"ref":"near-birth"}]}`,
				`{"handle":"far","gender":2,"primary_name":{"first_name":"Alice","surname_list":[{"surname":"Example"}]},"birth_ref_index":0,"event_ref_list":[{"ref":"far-birth"}]}`,
				`{"handle":"typo","primary_name":{"first_name":"Alcie","surname_list":[{"surname":"Example"}]}}`,
				`{"handle":"male","gender":1,"primary_name":{"first_name":"Alice","surname_list":[{"surname":"Example"}]}}`,
			} {
				fake.SeedJSON(t, "people", row)
			}
			fake.SeedJSON(t, "events", `{"handle":"near-birth","type":"Birth","date":{"dateval":[0,0,1881,false]}}`)
			fake.SeedJSON(t, "events", `{"handle":"far-birth","type":"Birth","date":{"dateval":[0,0,1900,false]}}`)
			branch, _ := importFixture(t)
			path := filepath.Join(t.TempDir(), "matches.json")
			args := []string{"import", "match", branch, "--output", path}
			if show {
				args = append(args, "--include-opposite-sex")
			}
			executeImport(t, base, args...)
			mapping, err := importplan.LoadMapping(t.Context(), path)
			if err != nil {
				t.Fatal(err)
			}
			record := mapping.Records[slices.IndexFunc(mapping.Records, func(r importplan.Match) bool { return r.Source == "person:1" })]
			if record.Sex != "female" || record.Birth != "1880" {
				t.Fatal("source vitals missing", record)
			}
			handles := []string{}
			for _, candidate := range record.Candidates {
				handles = append(handles, candidate.Handle)
			}
			want := []string{"near", "typo", "far"}
			if show {
				want = []string{"near", "typo", "far", "male"}
			}
			if !slices.Equal(handles, want) || record.HiddenOppositeSex != map[bool]int{false: 1, true: 0}[show] {
				t.Fatal("candidates not ranked by agreements and conflicts", handles, record.HiddenOppositeSex)
			}
			near, far := record.Candidates[0], record.Candidates[2]
			if near.Sex != "female" || !slices.Equal(near.Reasons, []string{"name agrees", "birth year close (1 apart)"}) || len(near.Conflicts) != 0 || !slices.Equal(far.Conflicts, []string{"birth years differ (20 apart)"}) {
				t.Fatal("vital year comparison unexplained", near, far)
			}
			if show && !slices.Equal(record.Candidates[3].Conflicts, []string{"sex differs"}) {
				t.Fatal("opposite-sex candidate unmarked", record.Candidates[3])
			}
		})
	}
}

func TestExternalIdentityOwnerWithDifferentNameAndSexNeedsReview(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"owner","gramps_id":"I1","gender":1,"primary_name":{"first_name":"Robert","surname_list":[{"surname":"Other"}]},"attribute_list":[{"type":"Ancestry ID","value":"100:1030:200"}]}`)
	fake.SeedJSON(t, "people", `{"handle":"pat","gender":1,"primary_name":{"first_name":"Pat","surname_list":[{"surname":"Example"}]},"attribute_list":[{"type":"Ancestry ID","value":"101:1030:200"}]}`)
	branch, _ := importFixture(t)
	path := filepath.Join(t.TempDir(), "matches.json")
	executeImport(t, base, "import", "match", branch, "--output", path)
	mapping, err := importplan.LoadMapping(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range mapping.Records {
		switch record.Source {
		case "person:1":
			if record.Action != "unresolved" || record.Ref != "" || len(record.Candidates) != 1 || record.Candidates[0].Handle != "owner" || record.Candidates[0].Sex != "male" || !slices.Equal(record.Candidates[0].Conflicts, []string{"name differs", "sex differs"}) {
				t.Fatal("disagreeing external identity owner approved", record)
			}
		case "person:2":
			if record.Action != "existing" || record.Ref != "pat" || len(record.Candidates) != 0 {
				t.Fatal("agreeing external identity owner not matched", record)
			}
		}
	}
}
