package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/importplan"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestImportFamilyCandidatesRequireReviewAndRetainMetadata(t *testing.T) {
	t.Parallel()
	for _, automatic := range []bool{true, false} {
		t.Run(fmt.Sprint(automatic), func(t *testing.T) {
			fake, base := recordServer(t)
			for index, handle := range []string{"a", "b", "c"} {
				identities := []any{}
				if automatic {
					identities = []any{map[string]any{"type": "Ancestry ID", "value": fmt.Sprintf("%d:1030:200", 100+index)}}
				}
				person := resource.Object{"handle": handle, "gramps_id": fmt.Sprintf("I%d", index), "primary_name": map[string]any{"first_name": []string{"Alice", "Pat", "Jo"}[index]}, "attribute_list": identities, "family_list": []string{}, "parent_family_list": []string{}}
				if index == 0 {
					person["parent_family_list"] = []string{"family"}
				} else {
					person["family_list"] = []string{"family"}
				}
				data, _ := resource.Encode(person)
				fake.SeedJSON(t, "people", string(data))
			}
			fake.SeedJSON(t, "families", `{"handle":"family","gramps_id":"F1","father_handle":"b","mother_handle":"c","type":"Unmarried","child_ref_list":[{"ref":"a","frel":"Adopted","mrel":"Stepchild","private":true,"citation_list":[],"note_list":[],"unknown":{"number":9007199254740993}}],"unknown":"family detail"}`)
			fake.SeedJSON(t, "families", `{"handle":"other","father_handle":"b","mother_handle":"someone-else","child_ref_list":[{"ref":"a"}]}`)
			branch, _ := importFixture(t)
			mappingPath := filepath.Join(t.TempDir(), "matches.json")
			executeImport(t, base, "import", "match", branch, "--create-unmatched", "--output", mappingPath)
			mapping, err := importplan.LoadMapping(t.Context(), mappingPath)
			if err != nil {
				t.Fatal(err)
			}
			familyIndex := -1
			for i := range mapping.Records {
				r := &mapping.Records[i]
				if r.Kind == "person" {
					r.Action = "existing"
					r.Ref = map[string]string{"person:1": "a", "person:2": "b", "person:3": "c"}[r.Source]
				}
				if r.Source == "family:5" {
					familyIndex = i
				}
			}
			if familyIndex < 0 {
				t.Fatal("family source missing")
			}
			family := &mapping.Records[familyIndex]
			if automatic {
				if family.Action != "unresolved" || len(family.FamilyCandidates) != 1 || family.FamilyCandidates[0].Handle != "family" || family.FamilyCandidates[0].Record.Str("unknown") != "family detail" {
					t.Fatal("family identity auto-approved or context lost", family)
				}
			} else {
				data, _ := json.Marshal(mapping)
				testcheck.Require(t).Error(os.WriteFile(mappingPath, data, 0600))
				report := importReview(t, base, "import", "prepare", branch, "--mapping", mappingPath, "--dry-run")
				candidates := resource.List(report.Obj("family_candidates")["family:5"])
				if len(candidates) != 1 || candidates[0].Str("handle") != "family" || candidates[0].Obj("record").Str("unknown") != "family detail" {
					t.Fatal("newly resolved endpoints didn't reveal family", report)
				}
			}
			family.Action, family.Ref = "create", ""
			data, _ := json.Marshal(mapping)
			testcheck.Require(t).Error(os.WriteFile(mappingPath, data, 0600))
			if _, _, err := execute(t, "", append(base, "import", "prepare", branch, "--mapping", mappingPath, "--dry-run")...); err == nil {
				t.Fatal("implicit duplicate family approved")
			}
			family.FamilyChoice = "create"
			data, _ = json.Marshal(mapping)
			testcheck.Require(t).Error(os.WriteFile(mappingPath, data, 0600))
			report := importReview(t, base, "import", "prepare", branch, "--mapping", mappingPath, "--dry-run")
			if !strings.Contains(string(mustJSON(t, report["issues"])), "existing child I0 (person:1) would gain another parent family besides family;") {
				t.Fatal("additional parent family for an existing child wasn't flagged", report["issues"])
			}
			executeImport(t, base, "import", "prepare", branch, "--mapping", mappingPath, "--dry-run", "--accept-omission", "parent_family:family:5")
			family.Action, family.Ref, family.FamilyChoice = "existing", "family", ""
			data, _ = json.Marshal(mapping)
			testcheck.Require(t).Error(os.WriteFile(mappingPath, data, 0600))
			before := fake.Record(resource.Families, "family")
			plan := filepath.Join(t.TempDir(), "plan.json")
			executeImport(t, base, "import", "prepare", branch, "--mapping", mappingPath, "--output", plan)
			executeImport(t, base, "reconcile", "apply", plan)
			after := fake.Record(resource.Families, "family")
			if len(fake.Records(resource.Families)) != 2 || after.Str("type") != "Unmarried" || after.Str("unknown") != "family detail" || !reflect.DeepEqual(before["child_ref_list"], after["child_ref_list"]) {
				t.Fatal("family reuse changed relationship metadata", before, after)
			}
		})
	}
}

func TestImportFamilyCandidatesFollowAnyResolvedEndpoint(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	for index, handle := range []string{"a", "b"} {
		fake.SeedJSON(t, "people", fmt.Sprintf(`{"handle":%q,"gramps_id":"I%d","primary_name":{"first_name":%q}}`, handle, index, []string{"Alice", "Pat"}[index]))
	}
	fake.SeedJSON(t, "families", `{"handle":"family","father_handle":"b","mother_handle":"c","child_ref_list":[]}`)
	fake.SeedJSON(t, "families", `{"handle":"other","father_handle":null,"mother_handle":"someone-else","child_ref_list":[{"ref":"a"}]}`)
	fake.SeedJSON(t, "families", `{"handle":"unrelated","father_handle":"someone-else","mother_handle":"c","child_ref_list":[{"ref":"a"}]}`)
	branch, _ := importFixture(t)
	path := filepath.Join(t.TempDir(), "mapping.json")
	executeImport(t, base, "import", "match", branch, "--create-unmatched", "--output", path)
	mapping, err := importplan.LoadMapping(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	for i := range mapping.Records {
		r := &mapping.Records[i]
		if ref := map[string]string{"person:1": "a", "person:2": "b"}[r.Source]; ref != "" {
			r.Action, r.Ref = "existing", ref
		}
	}
	data, _ := json.Marshal(mapping)
	testcheck.Require(t).Error(os.WriteFile(path, data, 0600))
	report := importReview(t, base, "import", "prepare", branch, "--mapping", path, "--dry-run")
	candidates := resource.List(report.Obj("family_candidates")["family:5"])
	if len(candidates) != 2 || candidates[0].Str("handle") != "family" || candidates[1].Str("handle") != "other" {
		t.Fatal("families sharing one resolved parent or child weren't suggested", candidates)
	}
	if reasons := fmt.Sprint(candidates[0]["reasons"], candidates[1]["reasons"]); reasons != "[resolved father agrees] [1 resolved child endpoints agree]" {
		t.Fatal("unexpected candidate reasons", reasons)
	}
}

func TestImportFamilyCandidateSnapshotIsGuarded(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	for index, handle := range []string{"a", "b", "c"} {
		fake.SeedJSON(t, "people", fmt.Sprintf(`{"handle":%q,"attribute_list":[{"type":"Ancestry ID","value":"%d:1030:200"}],"primary_name":{"first_name":%q}}`, handle, 100+index, []string{"Alice", "Pat", "Jo"}[index]))
	}
	fake.SeedJSON(t, "families", `{"handle":"family","father_handle":"b","mother_handle":"c","type":"Married","child_ref_list":[{"ref":"a"}]}`)
	fake.SeedJSON(t, "families", `{"handle":"second","father_handle":"b","mother_handle":"c","type":"Married","child_ref_list":[]}`)
	branch, _ := importFixture(t)
	path := filepath.Join(t.TempDir(), "mapping.json")
	executeImport(t, base, "import", "match", branch, "--output", path)
	mapping, err := importplan.LoadMapping(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	for i := range mapping.Records {
		if mapping.Records[i].Kind == "family" {
			if mapping.Records[i].Action != "unresolved" || len(mapping.Records[i].FamilyCandidates) != 2 {
				t.Fatal("ambiguous families auto-approved", mapping.Records[i])
			}
			mapping.Records[i].Action, mapping.Records[i].Ref = "existing", "family"
		}
	}
	data, _ := json.Marshal(mapping)
	testcheck.Require(t).Error(os.WriteFile(path, data, 0600))
	fake.SeedJSON(t, "families", `{"handle":"family","father_handle":"b","mother_handle":"c","type":"Unmarried","child_ref_list":[{"ref":"a"}]}`)
	start := len(fake.Requests())
	_, _, err = execute(t, "", append(base, "import", "prepare", branch, "--mapping", path, "--dry-run")...)
	if err == nil || !strings.Contains(err.Error(), "changed after matching") || len(mutations(fake.Requests()[start:])) != 0 {
		t.Fatal("stale family review wasn't guarded", err)
	}
}
