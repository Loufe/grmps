package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/importplan"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/rootsmagicfake"
)

func reviewedCorrectionMapping(t *testing.T, base []string, branch, prior string) string {
	t.Helper()
	mapping := saveComparisonMatches(t, base, branch, prior)
	m, err := importplan.LoadMapping(t.Context(), mapping)
	if err != nil {
		t.Fatal(err)
	}
	old := mustImportPlan(t, prior)
	for i := range m.Records {
		// This fixture explicitly identifies the same family despite source edits.
		if m.Records[i].Source == "family:5" {
			m.Records[i].Action = "existing"
			m.Records[i].Ref = old.Results["src_family_5"].Handle
			m.Records[i].Snapshot = nil
		}
	}
	if err := os.WriteFile(mapping, mustJSON(t, m), 0600); err != nil {
		t.Fatal(err)
	}
	return mapping
}
func correctionPreview(t *testing.T, base []string, branch, mapping string, flags ...string) resource.Object {
	t.Helper()
	args := append(append([]string{}, base...), "import", "prepare", branch, "--mapping", mapping, "--dry-run")
	output, _, _ := execute(t, "", append(args, flags...)...)
	var report resource.Object
	if err := jsoninput.Decode([]byte(output), &report); err != nil {
		t.Fatal(err, output)
	}
	return report
}
func correctionPlan(t *testing.T, base []string, branch, mapping string, keys ...string) string {
	t.Helper()
	args := correctionArgs(correctionPreview(t, base, branch, mapping), branch, mapping, keys...)
	plan := filepath.Join(t.TempDir(), "corrected.json")
	executeImport(t, base, append(args, "--output", plan)...)
	return plan
}

func correctionArgs(preview resource.Object, branch, mapping string, keys ...string) []string {
	args := []string{"import", "prepare", branch, "--mapping", mapping}
	for _, change := range resource.List(preview.Obj("comparison")["changes"]) {
		if change["review_required"] == true {
			args = append(args, "--accept-change", change.Str("key"))
		}
	}
	for _, key := range keys {
		args = append(args, "--correct-link", key)
	}
	return args
}
func findCorrection(t *testing.T, report resource.Object, key string) resource.Object {
	t.Helper()
	for _, c := range resource.List(report.Obj("comparison")["link_corrections"]) {
		if c.Str("key") == key {
			return c
		}
	}
	t.Fatal("missing link correction", key, report)
	return nil
}

func TestReviewedSourceLinkRemovalsPreserveResearchAndReciprocalMemberships(t *testing.T) {
	t.Parallel()
	fake, base, _, prior := comparisonImport(t)
	old := mustImportPlan(t, prior)
	person := old.Results["src_person_1"].Handle
	father := old.Results["src_person_2"].Handle
	family := old.Results["src_family_5"].Handle
	event := old.Results["src_event_7"].Handle
	executeImport(t, base, "people", "edit", person, "--given", "Research Alice")
	executeImport(t, base, "people", "edit", father, "--given", "Research Pat")
	second, _ := importFixture(t, rootsmagicfake.TreeShareSupportingFixture, "UPDATE FamilyTable SET FatherID=0 WHERE FamilyID=5; DELETE FROM CitationLinkTable WHERE OwnerType=2 AND OwnerID=7; DELETE FROM EventTable WHERE EventID=7;")
	mapping := reviewedCorrectionMapping(t, base, second, prior)
	preview := correctionPreview(t, base, second, mapping)
	parent := findCorrection(t, preview, "set_father:family:5")
	detach := findCorrection(t, preview, "remove_event:person:1:event:7")
	if parent.Str("blocked") != "" || detach.Str("blocked") != "" || len(resource.List(preview["correction_effects"])) != 0 {
		t.Fatal("unchanged source-owned links blocked or silently selected", preview)
	}
	args := correctionArgs(preview, second, mapping, "set_father:family:5", "remove_event:person:1:event:7")
	commandText(t, base, append(args, "--dry-run"), "Link corrections (2)", "set_father:family:5", "set_father:family:5\n    Reciprocal memberships: 3", "Event references:      1 entry → 0 entries", "remove_event:person:1:event:7")
	plan := correctionPlan(t, base, second, mapping, "set_father:family:5", "remove_event:person:1:event:7")
	executeImport(t, base, "reconcile", "check", plan)
	executeImport(t, base, "reconcile", "apply", plan)
	stored := fake.Record(resource.People, person)
	if stored.Obj("primary_name").Str("first_name") != "Research Alice" || stored.Str("birth_ref_index") != "-1" || len(resource.List(stored["event_ref_list"])) != 0 || fake.Record(resource.Events, event) == nil {
		t.Fatal("detach lost research, retained the link or deleted evidence", stored)
	}
	parentRecord := fake.Record(resource.People, father)
	if fake.Record(resource.Families, family).Str("father_handle") != "" || slices.Contains(correctionHandles(parentRecord["family_list"]), family) || parentRecord.Obj("primary_name").Str("first_name") != "Research Pat" {
		t.Fatal("parent removal failed reciprocal verification or replaced research", parentRecord)
	}
	saved := mustImportPlan(t, plan)
	if len(saved.Provenance.ReviewedLinks) != 2 {
		t.Fatal("correction reviews not saved")
	}
	again := saveComparisonMatches(t, base, second, plan)
	repeat := filepath.Join(t.TempDir(), "repeat.json")
	executeImport(t, base, "import", "prepare", second, "--mapping", again, "--output", repeat)
	repeated := mustImportPlan(t, repeat)
	if len(repeated.Steps)+len(repeated.Families)+len(repeated.Uploads) != 0 {
		t.Fatal("corrected repeat produced writes", repeated.Steps)
	}
}

func TestLinkCorrectionRejectsManualReferenceEditsAndStalePreparedOwners(t *testing.T) {
	t.Parallel()
	for _, stage := range []string{"before review", "after preparation"} {
		t.Run(stage, func(t *testing.T) {
			fake, base, _, prior := comparisonImport(t)
			old := mustImportPlan(t, prior)
			handle := old.Results["src_person_1"].Handle
			second, _ := importFixture(t, rootsmagicfake.TreeShareSupportingFixture, "DELETE FROM CitationLinkTable WHERE OwnerType=2 AND OwnerID=7; DELETE FROM EventTable WHERE EventID=7;")
			mapping := reviewedCorrectionMapping(t, base, second, prior)
			plan := ""
			if stage == "after preparation" {
				plan = correctionPlan(t, base, second, mapping, "remove_event:person:1:event:7")
			}
			person := fake.Record(resource.People, handle)
			resource.List(person["event_ref_list"])[0]["future_review"] = "Manual qualification"
			fake.Seed(t, "people", person)
			start := len(fake.Requests())
			if stage == "before review" {
				mapping = reviewedCorrectionMapping(t, base, second, prior)
				report := correctionPreview(t, base, second, mapping)
				if findCorrection(t, report, "remove_event:person:1:event:7").Str("blocked") == "" {
					t.Fatal("manual link change was not protected")
				}
				report = correctionPreview(t, base, second, mapping, "--correct-link", "remove_event:person:1:event:7")
				if report["ready"] != false {
					t.Fatal("blocked correction was accepted")
				}
			} else {
				_, _, err := execute(t, "", append(base, "reconcile", "apply", plan)...)
				if err == nil {
					t.Fatal("stale correction overwrote an intervening edit")
				}
			}
			if len(mutations(fake.Requests()[start:])) != 0 {
				t.Fatal("blocked correction sent writes")
			}
		})
	}
}

func TestReviewedChildRelationshipAndRemovalKeepEvidenceAndNativeMemberships(t *testing.T) {
	t.Parallel()
	for _, action := range []string{"relationship", "remove"} {
		t.Run(action, func(t *testing.T) {
			fake, base, branch, prior := comparisonImport(t)
			old := mustImportPlan(t, prior)
			family := old.Results["src_family_5"].Handle
			child := old.Results["src_person_1"].Handle
			bundle, err := collection.LoadBundle(t.Context(), branch)
			if err != nil {
				t.Fatal(err)
			}
			bundle.Origin.SHA256 = strings.Repeat("d", 64)
			key := "set_child_relationship:family:5:person:1"
			if action == "relationship" {
				for i := range bundle.Links {
					if bundle.Links[i].Kind == "child" {
						bundle.Links[i].Child = &collection.ChildLink{Father: collection.ChildRelation{Type: "Adopted"}, Mother: collection.ChildRelation{Type: "Adopted"}}
					}
				}
			} else {
				bundle.Links = slices.DeleteFunc(bundle.Links, func(l collection.Link) bool { return l.Kind == "child" })
				key = "remove_child:family:5:person:1"
			}
			second := filepath.Join(t.TempDir(), "updated.json")
			if err := writeNewJSON(second, bundle); err != nil {
				t.Fatal(err)
			}
			mapping := reviewedCorrectionMapping(t, base, second, prior)
			plan := correctionPlan(t, base, second, mapping, key)
			executeImport(t, base, "reconcile", "apply", plan)
			children := resource.List(fake.Record(resource.Families, family)["child_ref_list"])
			person := fake.Record(resource.People, child)
			if action == "relationship" {
				if len(children) != 1 || children[0].Str("frel") != "Adopted" || children[0].Str("mrel") != "Adopted" || !slices.Contains(correctionHandles(person["parent_family_list"]), family) {
					t.Fatal("relationship correction lost reference or membership", children, person)
				}
			} else if len(children) != 0 || slices.Contains(correctionHandles(person["parent_family_list"]), family) {
				t.Fatal("removed child retained native reciprocal membership", children, person)
			}
		})
	}
}

func TestLaterImportRetainsManuallyClearedPrimaryAndDemotedReference(t *testing.T) {
	t.Parallel()
	fake, base, branch, prior := comparisonImport(t)
	old := mustImportPlan(t, prior)
	person := old.Results["src_person_1"].Handle
	executeImport(t, base, "people", "clear-primary", person, "--primary", "birth")
	mapping := saveComparisonMatches(t, base, branch, prior)
	plan := filepath.Join(t.TempDir(), "preserved.json")
	executeImport(t, base, "import", "prepare", branch, "--mapping", mapping, "--output", plan)
	saved := mustImportPlan(t, plan)
	if len(saved.Steps)+len(saved.Families)+len(saved.Uploads) != 0 {
		t.Fatal("unchanged source reselected a manually cleared primary", saved.Steps)
	}
	stored := fake.Record(resource.People, person)
	if stored.Str("birth_ref_index") != "-1" || resource.List(stored["event_ref_list"])[0].Str("role") != "Unknown" {
		t.Fatal("manual unset decision lost", stored)
	}
}

func correctionHandles(value any) []string {
	handles := []string{}
	list, _ := value.([]any)
	for _, item := range list {
		if handle, ok := item.(string); ok {
			handles = append(handles, handle)
		}
	}
	return handles
}

func TestReviewedParentReplacementWaitsForNewPersonAndUnlinksOldParent(t *testing.T) {
	t.Parallel()
	fake, base, _, prior := comparisonImport(t)
	old := mustImportPlan(t, prior)
	oldFather := old.Results["src_person_2"].Handle
	family := old.Results["src_family_5"].Handle
	second, _ := importFixture(t, rootsmagicfake.TreeShareSupportingFixture, `INSERT INTO PersonTable VALUES(4,0,'new-father',''); INSERT INTO NameTable VALUES(41,4,'New source father','Other','','','',0,1,1850,1920,''); UPDATE FamilyTable SET FatherID=4 WHERE FamilyID=5;`)
	mapping := reviewedCorrectionMapping(t, base, second, prior)
	plan := correctionPlan(t, base, second, mapping, "set_father:family:5")
	executeImport(t, base, "reconcile", "apply", plan)
	applied := mustImportPlan(t, plan)
	newFather := applied.Results["src_person_4"].Handle
	if fake.Record(resource.Families, family).Str("father_handle") != newFather || !slices.Contains(correctionHandles(fake.Record(resource.People, newFather)["family_list"]), family) || slices.Contains(correctionHandles(fake.Record(resource.People, oldFather)["family_list"]), family) {
		t.Fatal("replacement failed native reciprocal links")
	}
}

func TestMultipleReviewedVitalRemovalsDoNotLeaveDemotedLinksBehind(t *testing.T) {
	t.Parallel()
	extra := `INSERT INTO EventTable VALUES(70,1,0,1,8,0,'D.+18810000..+00000000..',0,'Alternative birth',''); UPDATE EventTable SET IsPrimary=1 WHERE EventID=7;`
	fake, base, _, prior := comparisonImport(t, extra)
	old := mustImportPlan(t, prior)
	person := old.Results["src_person_1"].Handle
	second, _ := importFixture(t, rootsmagicfake.TreeShareSupportingFixture, `DELETE FROM CitationLinkTable WHERE OwnerType=2 AND OwnerID=7; DELETE FROM EventTable WHERE EventID=7;`)
	mapping := reviewedCorrectionMapping(t, base, second, prior)
	plan := correctionPlan(t, base, second, mapping, "remove_event:person:1:event:7", "remove_event:person:1:event:70")
	executeImport(t, base, "reconcile", "apply", plan)
	if refs := resource.List(fake.Record(resource.People, person)["event_ref_list"]); len(refs) != 0 {
		t.Fatal("earlier primary clearing left a reviewed removal attached", refs)
	}
}
