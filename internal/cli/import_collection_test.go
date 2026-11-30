package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/collection/rootsmagic"
	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/importplan"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/rootsmagicfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/write/reconcile"
)

func importFixture(t *testing.T, statements ...string) (string, collection.Bundle) {
	t.Helper()
	statements = append([]string{"UPDATE ChildTable SET RelMother=0; INSERT INTO AncestryTable VALUES(2,0,2,'101:1030:200','200'),(3,0,3,'102:1030:200','200');"}, statements...)
	db := rootsmagicfake.New(t, statements...)
	root := t.TempDir()
	for _, folder := range []string{"scans", "other"} {
		if err := os.Mkdir(filepath.Join(root, folder), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, folder, "page.jpg"), []byte("original evidence"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	s, err := rootsmagic.Read(context.Background(), db, collection.ReadOptions{MediaRoot: root})
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := s.Extract(context.Background(), collection.Selection{People: []string{"person:1"}, Ancestors: 1, MaxPeople: 100})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "branch.json")
	if err := writeNewJSON(path, bundle); err != nil {
		t.Fatal(err)
	}
	return path, bundle
}
func executeImport(t *testing.T, base []string, args ...string) resource.Object {
	t.Helper()
	out, diagnostics, err := execute(t, "", append(base, args...)...)
	if err != nil {
		t.Fatalf("%v: %v %s", args, err, diagnostics)
	}
	var value resource.Object
	if err := jsoninput.Decode([]byte(out), &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func importReview(t *testing.T, base []string, args ...string) resource.Object {
	t.Helper()
	out, _, err := execute(t, "", append(base, args...)...)
	if err == nil {
		t.Fatal("unreviewed import returned success", args)
	}
	var value resource.Object
	if err := jsoninput.Decode([]byte(out), &value); err != nil {
		t.Fatal(err, out)
	}
	if value["ready"] != false {
		t.Fatal("unreviewed preview was ready", value)
	}
	return value
}

func TestNativeImportPreservesSharedRepositoryAndPartialDates(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	branch, _ := importFixture(t, rootsmagicfake.RepositoryFixture, rootsmagicfake.TreeShareSupportingFixture, `
UPDATE EventTable SET Date='D-+19100000..+19160000..' WHERE EventID=9;
INSERT INTO FactTypeTable VALUES(3,'Burial');
INSERT INTO EventTable VALUES(10,3,0,1,8,0,'D.+00001106..+00000000..',0,'Burial details','');
INSERT INTO SourceTable VALUES(21,'Another register',NULL,0);
INSERT INTO CitationTable VALUES(31,21,NULL,'Burial entry','');
INSERT INTO CitationLinkTable VALUES(4,31,2,10,0);
INSERT INTO AddressLinkTable VALUES(61,3,50,21,0,'');`)
	mapping := filepath.Join(t.TempDir(), "matches.json")
	executeImport(t, base, "import", "match", branch, "--create-unmatched", "--output", mapping)
	planPath := filepath.Join(t.TempDir(), "plan.json")
	start := len(fake.Requests())
	executeImport(t, base, "import", "prepare", branch, "--mapping", mapping, "--accept-omission", "unconverted:repository:50", "--output", planPath)
	if len(mutations(fake.Requests()[start:])) != 0 {
		t.Fatal("repository preparation wrote records")
	}
	executeImport(t, base, "reconcile", "check", planPath)
	executeImport(t, base, "reconcile", "apply", planPath)
	plan := mustImportPlan(t, planPath)
	repository := fake.Record(resource.Repositories, plan.Results["src_repository_50"].Handle)
	addresses := resource.List(repository["address_list"])
	urls := resource.List(repository["urls"])
	if len(fake.Records(resource.Repositories)) != 1 || repository.Str("name") != "Example archive" || len(addresses) != 1 || addresses[0].Str("street") != "First street\nSecond line" || addresses[0].Str("phone") != "111; 222" || addresses[0].Str("postal") != "12345" || len(urls) != 2 || urls[0].Str("path") != "https://example.invalid/archive" || urls[1].Str("path") != "mailto:archive@example.invalid" {
		t.Fatal("repository/contact details lost", repository)
	}
	for _, key := range []string{"src_source_20", "src_source_21"} {
		source := fake.Record(resource.Sources, plan.Results[key].Handle)
		refs := resource.List(source["reporef_list"])
		if len(refs) != 1 || refs[0].Str("ref") != repository.Str("handle") {
			t.Fatal("sources no longer share one repository", source)
		}
	}
	repositoryNote := fake.Record(resource.Notes, plan.Results["src_repository_50_evidence"].Handle).Obj("text").Str("string")
	if !strings.Contains(repositoryNote, "Repository note") || !strings.Contains(repositoryNote, "Fax: 333") || !strings.Contains(repositoryNote, "Phone2: 222") {
		t.Fatal("original repository details lost", repositoryNote)
	}
	for key, want := range map[string]string{"src_event_9": "between 1910 and 1916", "src_event_10": "--11-06"} {
		event := fake.Record(resource.Events, plan.Results[key].Handle)
		if dates.DateText(event.Obj("date")) != want {
			t.Fatal("partial/range date lost", event)
		}
	}
	// The source-specific link details are evidence on that source, rather
	// than a fabricated call number or a note shared with every source.
	source := fake.Record(resource.Sources, plan.Results["src_source_20"].Handle)
	found := false
	for _, ref := range source["note_list"].([]any) {
		text := fake.Record(resource.Notes, ref.(string)).Obj("text").Str("string")
		found = found || strings.Contains(text, "Original repository link details")
	}
	if !found {
		t.Fatal("repository association details lost", source)
	}
	for key, want := range map[string]string{"src_citation_30": "900:9000:200", "src_media_40": "opaque-media-key"} {
		noteHandle := plan.Results[key+"_evidence"].Handle
		text := fake.Record(resource.Notes, noteHandle).Obj("text").Str("string")
		if !strings.Contains(text, "RootsMagic TreeShare anID: "+want) {
			t.Fatal("TreeShare supporting identifier lost", key, text)
		}
		kind := resource.Citations
		if key == "src_media_40" {
			kind = resource.Media
		}
		owner := fake.Record(kind, plan.Results[key].Handle)
		if !strings.Contains(fmt.Sprint(owner["note_list"]), noteHandle) {
			t.Fatal("TreeShare note lost owner association", key, owner)
		}
	}
	secondMapping := filepath.Join(t.TempDir(), "second-matches.json")
	executeImport(t, base, "import", "match", branch, "--mapping", planPath, "--output", secondMapping)
	secondPlan := filepath.Join(t.TempDir(), "second-plan.json")
	executeImport(t, base, "import", "prepare", branch, "--mapping", secondMapping, "--output", secondPlan)
	loaded := mustImportPlan(t, secondPlan)
	if len(loaded.Steps) != 0 || len(loaded.Families) != 0 || len(loaded.Uploads) != 0 {
		t.Fatal("re-import duplicated repository links, contact evidence or dates", loaded)
	}
}

// RootsMagic keeps mailing addresses and coordinates in native columns; they
// convert to Gramps fields, and what Gramps cannot hold requires review.
func TestNativeImportConvertsAddressesAndCoordinates(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	branch, _ := importFixture(t, rootsmagicfake.RepositoryFixture, `
INSERT INTO AddressTable VALUES(70,0,'','1 Example road','Unit 2','Example city','Example state','A1A 1A1','Example country','555-0100','555-0101','','home@example.invalid','',0,0,'Address note');
INSERT INTO AddressLinkTable VALUES(71,0,70,1,0,'');
INSERT INTO AddressTable VALUES(72,0,'Family home','2 Example lane','','Example city','','','','','','','','',0,0,'');
INSERT INTO AddressLinkTable VALUES(73,1,72,5,0,'');
ALTER TABLE PlaceTable ADD COLUMN Latitude INTEGER;
ALTER TABLE PlaceTable ADD COLUMN Longitude INTEGER;
UPDATE PlaceTable SET Latitude=454215000, Longitude=-756972005 WHERE PlaceID=8;`)
	mapping := filepath.Join(t.TempDir(), "matches.json")
	executeImport(t, base, "import", "match", branch, "--create-unmatched", "--output", mapping)
	preview := importReview(t, base, "import", "prepare", branch, "--mapping", mapping, "--dry-run")
	issues := map[string]string{}
	for _, issue := range resource.List(preview["issues"]) {
		issues[issue.Str("code")+":"+issue.Str("source")] = issue.Str("message")
	}
	if !strings.Contains(issues["unconverted:address:70"], "Email, Note of person:1") || !strings.Contains(issues["address_owner:address:72"], "family-owned") {
		t.Fatal("unconvertible address content was not reported", preview["issues"])
	}
	planPath := filepath.Join(t.TempDir(), "plan.json")
	executeImport(t, base, "import", "prepare", branch, "--mapping", mapping, "--accept-omission", "unconverted:address:70", "--accept-omission", "address_owner:address:72", "--accept-omission", "unconverted:repository:50", "--output", planPath)
	executeImport(t, base, "reconcile", "apply", planPath)
	plan := mustImportPlan(t, planPath)
	addresses := resource.List(fake.Record(resource.People, plan.Results["src_person_1"].Handle)["address_list"])
	if len(addresses) != 1 || addresses[0].Str("street") != "1 Example road\nUnit 2" || addresses[0].Str("postal") != "A1A 1A1" || addresses[0].Str("phone") != "555-0100; 555-0101" || addresses[0].Str("city") != "Example city" {
		t.Fatal("person address lost native columns", addresses)
	}
	place := fake.Record(resource.Places, plan.Results["src_place_8"].Handle)
	if place.Str("lat") != "45.4215" || place.Str("long") != "-75.6972005" {
		t.Fatal("place coordinates lost", place)
	}
}

func TestNativeImportAppendsRepositoryLinksToReviewedSources(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "repositories", `{"handle":"archive","gramps_id":"R1","name":"Reviewed archive","type":"Library"}`)
	fake.SeedJSON(t, "repositories", `{"handle":"other","gramps_id":"R2","name":"Other archive","type":"Archive"}`)
	fake.SeedJSON(t, "sources", `{"handle":"register","gramps_id":"S1","title":"Reviewed register","author":"Reviewed author","reporef_list":[{"ref":"archive","call_number":"Reviewed locator","media_type":"Book","private":true,"future":9007199254740993},{"ref":"other","call_number":"Other locator","media_type":"Book"}]}`)
	before := fake.Record(resource.Sources, "register")
	branch, _ := importFixture(t, rootsmagicfake.RepositoryFixture)
	mapping := filepath.Join(t.TempDir(), "matches.json")
	executeImport(t, base, "import", "match", branch, "--create-unmatched", "--output", mapping)
	m, err := importplan.LoadMapping(t.Context(), mapping)
	if err != nil {
		t.Fatal(err)
	}
	for i := range m.Records {
		switch m.Records[i].Source {
		case "source:20":
			m.Records[i].Action, m.Records[i].Ref = "existing", "register"
		case "repository:50":
			m.Records[i].Action, m.Records[i].Ref = "existing", "archive"
		}
	}
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mapping, data, 0600); err != nil {
		t.Fatal(err)
	}
	planPath := filepath.Join(t.TempDir(), "plan.json")
	executeImport(t, base, "import", "prepare", branch, "--mapping", mapping, "--output", planPath)
	executeImport(t, base, "reconcile", "apply", planPath)
	after := fake.Record(resource.Sources, "register")
	refs := resource.List(after["reporef_list"])
	if after.Str("title") != before.Str("title") || after.Str("author") != before.Str("author") || len(refs) != 3 || !reflect.DeepEqual(after["reporef_list"].([]any)[:2], before["reporef_list"]) || refs[2].Str("ref") != "archive" || refs[2].Str("call_number") != "" {
		t.Fatal("reviewed source/repository metadata replaced", after)
	}
	repository := fake.Record(resource.Repositories, "archive")
	if repository.Str("name") != "Reviewed archive" || repository.Str("type") != "Library" {
		t.Fatal("existing repository changed", repository)
	}
	secondMapping := filepath.Join(t.TempDir(), "second-matches.json")
	executeImport(t, base, "import", "match", branch, "--mapping", planPath, "--output", secondMapping)
	secondPlan := filepath.Join(t.TempDir(), "second-plan.json")
	executeImport(t, base, "import", "prepare", branch, "--mapping", secondMapping, "--output", secondPlan)
	if len(mustImportPlan(t, secondPlan).Steps) != 0 {
		t.Fatal("existing-source re-import appended duplicate repository links")
	}
}

func TestNativeImportSelectsUnflaggedBirthAndDeath(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	branch, _ := importFixture(t, `INSERT INTO FactTypeTable VALUES(3,'Death');
INSERT INTO EventTable VALUES(10,3,0,1,8,0,'D.+19500000..+00000000..',0,'Death details','');`)
	mapping := filepath.Join(t.TempDir(), "matches.json")
	executeImport(t, base, "import", "match", branch, "--create-unmatched", "--output", mapping)
	planPath := filepath.Join(t.TempDir(), "plan.json")
	executeImport(t, base, "import", "prepare", branch, "--mapping", mapping, "--output", planPath)
	executeImport(t, base, "reconcile", "apply", planPath)
	plan := mustImportPlan(t, planPath)
	person := fake.Record(resource.People, plan.Results["src_person_1"].Handle)
	refs := resource.List(person["event_ref_list"])
	if person.Str("birth_ref_index") != "0" || person.Str("death_ref_index") != "1" || len(refs) != 2 || refs[0].Str("ref") != plan.Results["src_event_7"].Handle || refs[1].Str("ref") != plan.Results["src_event_10"].Handle {
		t.Fatal("unflagged native vital facts were not selected", person)
	}
	citation := fake.Record(resource.Citations, plan.Results["src_citation_30"].Handle)
	if len(resource.List(citation["media_list"])) != 1 {
		t.Fatal("primary selection lost citation-owned original media", citation)
	}
	start := len(fake.Requests())
	executeImport(t, base, "reconcile", "apply", planPath)
	if len(mutations(fake.Requests()[start:])) != 0 {
		t.Fatal("reapplying vital selections wrote duplicates")
	}
}

func TestNativeImportRequiresReviewForCompetingUnflaggedBirths(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	branch, _ := importFixture(t, `INSERT INTO EventTable VALUES(10,1,0,1,8,0,'D.+18810000..+00000000..',0,'Alternate birth','');`)
	mapping := filepath.Join(t.TempDir(), "matches.json")
	executeImport(t, base, "import", "match", branch, "--create-unmatched", "--output", mapping)
	planPath := filepath.Join(t.TempDir(), "plan.json")
	preview := importReview(t, base, "import", "prepare", branch, "--mapping", mapping, "--dry-run")
	if preview["ready"] != false || !strings.Contains(fmt.Sprint(preview["issues"]), "primary_birth") {
		t.Fatal("competing births did not require review", preview)
	}
	text, _, err := execute(t, "", append(slices.Clone(base), "import", "prepare", branch, "--mapping", mapping, "--dry-run", "--format", "text")...)
	for _, line := range []string{"Issues (", "primary_birth:person:1", "--accept-omission CODE:SOURCE", preview.Str("review_hash")} {
		if err == nil || !strings.Contains(text, line) {
			t.Fatalf("import preview lost an issue or its review command: %v\n%s", err, text)
		}
	}
	if _, _, err := execute(t, "", append(base, "import", "prepare", branch, "--mapping", mapping, "--output", planPath)...); err == nil {
		t.Fatal("unreviewed competing birth was saved")
	}
	deferredPath := filepath.Join(t.TempDir(), "deferred-plan.json")
	executeImport(t, base, "import", "prepare", branch, "--mapping", mapping, "--accept-omission", "primary_birth:person:1", "--output", deferredPath)
	accepted := filepath.Join(t.TempDir(), "accepted.txt")
	const acknowledgement = "# inspected competing birth claims\nprimary_birth:person:1\n"
	if err := os.WriteFile(accepted, []byte(acknowledgement), 0600); err != nil {
		t.Fatal(err)
	}
	for _, input := range []string{"@" + accepted, "@-"} {
		listedPath := filepath.Join(t.TempDir(), "listed-plan.json")
		if _, _, err := execute(t, acknowledgement, append(base, "import", "prepare", branch, "--mapping", mapping, "--accept-omission", input, "--output", listedPath)...); err != nil {
			t.Fatal("exact omission acknowledgement list failed", input, err)
		}
		if mustImportPlan(t, listedPath).Provenance.ReviewHash != preview.Str("review_hash") {
			t.Fatal("acknowledgement lists changed the reviewed effects")
		}
	}
	deferred := mustImportPlan(t, deferredPath)
	for _, step := range deferred.Steps {
		if step.Type == resource.People && step.After.Str("handle") == deferred.Results["src_person_1"].Handle {
			if step.After["birth_ref_index"] != nil || len(resource.List(step.After["event_ref_list"])) != 2 {
				t.Fatal("deferring primary selection lost a birth claim or chose one", step.After)
			}
		}
	}
	m, err := importplan.LoadMapping(t.Context(), mapping)
	if err != nil {
		t.Fatal(err)
	}
	for i := range m.Records {
		if m.Records[i].Source == "person:1" {
			m.Records[i].PrimaryEvents = map[string]string{"birth": "event:10"}
		}
	}
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mapping, data, 0600); err != nil {
		t.Fatal(err)
	}
	executeImport(t, base, "import", "prepare", branch, "--mapping", mapping, "--output", planPath)
	executeImport(t, base, "reconcile", "apply", planPath)
	plan := mustImportPlan(t, planPath)
	person := fake.Record(resource.People, plan.Results["src_person_1"].Handle)
	refs := resource.List(person["event_ref_list"])
	if person.Str("birth_ref_index") != "0" || len(refs) != 2 || refs[0].Str("ref") != plan.Results["src_event_10"].Handle {
		t.Fatal("reviewed primary choice lost either birth claim", person)
	}
}
func TestSelectiveImportPreservesExistingFactsAndEvidenceAndReusesMappings(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"alice","gramps_id":"I1","primary_name":{"first_name":"Existing Alice","surname_list":[{"surname":"Example","primary":true}],"future_name":"keep"},"alternate_names":[],"gender":2,"future":"keep","birth_ref_index":0,"event_ref_list":[{"ref":"older","role":"Primary","future_ref":"keep"}],"note_list":[]}`)
	fake.SeedJSON(t, "events", `{"handle":"older","gramps_id":"E1","type":"Birth","date":{"calendar":0,"modifier":0,"quality":0,"newyear":0,"dateval":[0,0,1879,false],"sortval":2407345,"text":""}}`)
	branch, _ := importFixture(t)
	mappingPath := filepath.Join(t.TempDir(), "matches.json")
	executeImport(t, base, "import", "match", branch, "--create-unmatched", "--output", mappingPath)
	m, err := importplan.LoadMapping(t.Context(), mappingPath)
	if err != nil {
		t.Fatal(err)
	}
	for i := range m.Records {
		if m.Records[i].Source == "person:1" {
			m.Records[i].Action = "existing"
			m.Records[i].Ref = "I1"
		}
		if m.Records[i].Source == "event:7" {
			m.Records[i].SupportingChoice = "create"
		}
	}
	data, _ := json.Marshal(m)
	testcheck.Require(t).Error(os.WriteFile(mappingPath, data, 0600))
	start := len(fake.Requests())
	planPath := filepath.Join(t.TempDir(), "plan.json")
	executeImport(t, base, "import", "prepare", branch, "--mapping", mappingPath, "--output", planPath)
	if len(mutations(fake.Requests()[start:])) != 0 {
		t.Fatal("prepare wrote")
	}
	executeImport(t, base, "reconcile", "apply", planPath)
	alice := fake.Record(resource.People, "alice")
	if alice.Str("gender") != "2" || alice.Str("future") != "keep" || alice.Obj("primary_name").Str("first_name") != "Existing Alice" || alice.Str("birth_ref_index") != "0" {
		t.Fatal("existing facts changed", alice)
	}
	names := resource.List(alice["alternate_names"])
	if len(names) != 2 || len(names[0]["citation_list"].([]any)) != 1 {
		t.Fatal("name evidence lost", names)
	}
	plan, err := reconcile.Load(t.Context(), planPath)
	if err != nil {
		t.Fatal(err)
	}
	citation := fake.Record(resource.Citations, plan.Results["src_citation_30"].Handle)
	if citation.Str("page") != "42" || len(resource.List(citation["media_list"])) != 1 || len(fake.Records(resource.People)) != 3 || len(fake.Records(resource.Families)) != 1 {
		t.Fatal("branch relationships/evidence missing", citation)
	}
	for _, row := range resource.List(citation["media_list"]) {
		if row.Str("ref") != plan.Results["src_media_40"].Handle {
			t.Fatal("citation media owner changed")
		}
	}
	start = len(fake.Requests())
	executeImport(t, base, "reconcile", "apply", planPath)
	if len(mutations(fake.Requests()[start:])) != 0 {
		t.Fatal("repeat apply wrote")
	}
	secondMapping := filepath.Join(t.TempDir(), "second.json")
	executeImport(t, base, "import", "match", branch, "--mapping", planPath, "--output", secondMapping)
	secondPlan := filepath.Join(t.TempDir(), "second-plan.json")
	executeImport(t, base, "import", "prepare", branch, "--mapping", secondMapping, "--output", secondPlan)
	loaded, err := reconcile.Load(t.Context(), secondPlan)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Uploads) != 0 || len(loaded.Steps) != 0 || len(loaded.Families) != 0 {
		t.Fatal("verified re-import produced changes", loaded)
	}
}
func TestSelectiveImportRequiresReviewAndBindsMappingToBundle(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"a","gramps_id":"I1","primary_name":{"first_name":"Alice","surname_list":[{"surname":"Example","primary":true}]}}`)
	branch, _ := importFixture(t)
	mapping := filepath.Join(t.TempDir(), "matches.json")
	executeImport(t, base, "import", "match", branch, "--create-unmatched", "--output", mapping)
	m, err := importplan.LoadMapping(t.Context(), mapping)
	if err != nil {
		t.Fatal(err)
	}
	if m.Records[0].Action != "unresolved" || len(m.Records[0].Candidates) != 1 {
		t.Fatal("name candidate auto-approved", m)
	}
	plan := filepath.Join(t.TempDir(), "plan.json")
	if _, _, err := execute(t, "", append(base, "import", "prepare", branch, "--mapping", mapping, "--output", plan)...); err == nil {
		t.Fatal("unresolved accepted")
	}
	m.Records[0].Action = "existing"
	m.Records[0].Ref = "I1"
	m.BundleSHA256 = fmt.Sprintf("%064d", 0)
	data, _ := json.Marshal(m)
	testcheck.Require(t).Error(os.WriteFile(mapping, data, 0600))
	if _, _, err := execute(t, "", append(base, "import", "prepare", branch, "--mapping", mapping, "--output", plan)...); err == nil {
		t.Fatal("changed bundle accepted")
	}
}

func TestSelectiveImportReusesScopedIdentitiesAfterNativeIDsChange(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	first, _ := importFixture(t)
	m1 := filepath.Join(t.TempDir(), "matches.json")
	executeImport(t, base, "import", "match", first, "--create-unmatched", "--output", m1)
	p1 := filepath.Join(t.TempDir(), "plan.json")
	executeImport(t, base, "import", "prepare", first, "--mapping", m1, "--output", p1)
	executeImport(t, base, "reconcile", "apply", p1)
	_, b2 := importFixture(t, `UPDATE PersonTable SET PersonID=PersonID+100;
 UPDATE NameTable SET OwnerID=OwnerID+100,NameID=NameID+100;
 UPDATE FamilyTable SET FatherID=FatherID+100,MotherID=MotherID+100;
 UPDATE ChildTable SET ChildID=ChildID+100;
 UPDATE EventTable SET OwnerID=OwnerID+100 WHERE OwnerType=0;
 UPDATE MediaLinkTable SET OwnerID=OwnerID+100 WHERE OwnerType=0;
 UPDATE CitationLinkTable SET OwnerID=OwnerID+100 WHERE OwnerType=7;
 UPDATE AncestryTable SET rmID=rmID+100;
 UPDATE PersonTable SET PersonID=PersonID-100;
 UPDATE NameTable SET OwnerID=OwnerID-100;
 UPDATE FamilyTable SET FatherID=FatherID-100,MotherID=MotherID-100;
 UPDATE ChildTable SET ChildID=ChildID-100;
 UPDATE EventTable SET OwnerID=OwnerID-100 WHERE OwnerType=0;
 UPDATE MediaLinkTable SET OwnerID=OwnerID-100 WHERE OwnerType=0;
 UPDATE AncestryTable SET rmID=rmID-100;`)
	// Name IDs actually changed, all database bytes and source checksum changed.
	if b2.Origin.SHA256 == mustImportPlan(t, p1).Provenance.SHA256 {
		t.Fatal("fixture did not change export")
	}
	branch := filepath.Join(t.TempDir(), "new-export.json")
	if err := writeNewJSON(branch, b2); err != nil {
		t.Fatal(err)
	}
	m2 := filepath.Join(t.TempDir(), "new-matches.json")
	executeImport(t, base, "import", "match", branch, "--mapping", p1, "--output", m2)
	matches, err := importplan.LoadMapping(t.Context(), m2)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range matches.Records {
		if m.Action != "existing" || !m.Reused {
			t.Fatalf("identity not reused: %s %s", m.Source, m.Action)
		}
	}
	p2 := filepath.Join(t.TempDir(), "new-plan.json")
	executeImport(t, base, "import", "prepare", branch, "--mapping", m2, "--output", p2)
	plan := mustImportPlan(t, p2)
	if len(plan.Steps) != 0 || len(plan.Families) != 0 || len(plan.Uploads) != 0 {
		t.Fatalf("renumbered names duplicated evidence: %d steps", len(plan.Steps))
	}
	if len(fake.Records(resource.Media)) != 2 {
		t.Fatal("equal files collapsed")
	}
}
func mustImportPlan(t *testing.T, path string) planmodel.Reconciliation {
	t.Helper()
	p, err := reconcile.Load(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLaterExportRetainsChangedPersonNotesAndReusesUnchangedEvidence(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	first, _ := importFixture(t)
	m1 := filepath.Join(t.TempDir(), "first-matches.json")
	executeImport(t, base, "import", "match", first, "--create-unmatched", "--output", m1)
	p1 := filepath.Join(t.TempDir(), "first-plan.json")
	executeImport(t, base, "import", "prepare", first, "--mapping", m1, "--output", p1)
	executeImport(t, base, "reconcile", "apply", p1)
	beforeNotes := len(fake.Records(resource.Notes))
	beforeEvents := len(fake.Records(resource.Events))
	second, _ := importFixture(t, "UPDATE PersonTable SET Note='Updated qualification' WHERE PersonID=1;")
	m2 := filepath.Join(t.TempDir(), "new-matches.json")
	executeImport(t, base, "import", "match", second, "--mapping", p1, "--output", m2)
	p2 := filepath.Join(t.TempDir(), "new-plan.json")
	executeImport(t, base, "import", "prepare", second, "--mapping", m2, "--accept-change", "source_changed:person:1", "--output", p2)
	executeImport(t, base, "reconcile", "apply", p2)
	if len(fake.Records(resource.Notes)) != beforeNotes+1 || len(fake.Records(resource.Events)) != beforeEvents {
		t.Fatalf("changed qualification lost or unchanged evidence duplicated: notes %d -> %d, events %d -> %d; plan %+v", beforeNotes, len(fake.Records(resource.Notes)), beforeEvents, len(fake.Records(resource.Events)), mustImportPlan(t, p2).Steps)
	}
	person := fake.Record(resource.People, mustImportPlan(t, p1).Results["src_person_1"].Handle)
	if len(person["note_list"].([]any)) != 2 {
		t.Fatal("old and new qualifications did not survive")
	}
}

func TestLaterExportAddsEvidenceURLsWithoutDuplicatingNotes(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	first, _ := importFixture(t)
	m1 := filepath.Join(t.TempDir(), "first-matches.json")
	executeImport(t, base, "import", "match", first, "--create-unmatched", "--output", m1)
	p1 := filepath.Join(t.TempDir(), "first-plan.json")
	executeImport(t, base, "import", "prepare", first, "--mapping", m1, "--output", p1)
	executeImport(t, base, "reconcile", "apply", p1)
	beforeNotes := len(fake.Records(resource.Notes))
	second, _ := importFixture(t, `INSERT INTO URLTable VALUES(2,0,1,'New profile','https://example.invalid/profile'),(3,4,30,'New evidence','https://example.invalid/evidence');`)
	m2 := filepath.Join(t.TempDir(), "new-matches.json")
	executeImport(t, base, "import", "match", second, "--mapping", p1, "--output", m2)
	p2 := filepath.Join(t.TempDir(), "new-plan.json")
	executeImport(t, base, "import", "prepare", second, "--mapping", m2, "--output", p2)
	executeImport(t, base, "reconcile", "apply", p2)
	person := fake.Record(resource.People, mustImportPlan(t, p1).Results["src_person_1"].Handle)
	urls := resource.List(person["urls"])
	if len(urls) != 1 || urls[0].Str("path") != "https://example.invalid/profile" || len(fake.Records(resource.Notes)) != beforeNotes+1 {
		t.Fatal("new URLs lost or unchanged evidence duplicated", urls, beforeNotes, len(fake.Records(resource.Notes)))
	}
	citation := fake.Record(resource.Citations, mustImportPlan(t, p1).Results["src_citation_30"].Handle)
	found := false
	for _, handle := range citation["note_list"].([]any) {
		note := fake.Record(resource.Notes, handle.(string))
		if note.Obj("text").Str("string") == "New evidence\nhttps://example.invalid/evidence" {
			found = true
		}
	}
	if !found {
		t.Fatal("new URL did not remain on its reused citation")
	}
	m3 := filepath.Join(t.TempDir(), "repeat-matches.json")
	executeImport(t, base, "import", "match", second, "--mapping", p2, "--output", m3)
	p3 := filepath.Join(t.TempDir(), "repeat-plan.json")
	executeImport(t, base, "import", "prepare", second, "--mapping", m3, "--output", p3)
	plan := mustImportPlan(t, p3)
	if len(plan.Steps) != 0 || len(plan.Families) != 0 || len(plan.Uploads) != 0 {
		t.Fatal("later-export re-import duplicated notes or evidence")
	}
}

func TestImportPrepareRequiresOutputBeforeReading(t *testing.T) {
	t.Parallel()
	absent := filepath.Join(t.TempDir(), "absent.json")
	out, _, err := execute(t, "", "import", "prepare", absent, "--mapping", absent)
	if ExitCode(err) != ExitUsage || out != "" || !strings.Contains(err.Error(), "--output") {
		t.Fatal("missing --output was not rejected before preparation", out, err)
	}
}

func TestImportPreparePublishesExclusivePrivatePlanAndFullResult(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	b := collection.Bundle{Version: collection.BundleVersion, Origin: collection.Origin{Format: "test", SHA256: strings.Repeat("a", 64)}, Complete: true, Selected: []string{"person:1"}, Selection: collection.Selection{People: []string{"person:1"}, MaxPeople: 100}, Records: []collection.Record{{Ref: "person:1", Kind: "person", Person: &collection.Person{Gender: "unknown"}}, {Ref: "name:1", Kind: "name", Name: &collection.Name{Given: "Alice", Surname: "Example"}}}, Links: []collection.Link{{From: "person:1", To: "name:1", Kind: "name"}}}
	branch := filepath.Join(t.TempDir(), "branch.json")
	if err := writeNewJSON(branch, b); err != nil {
		t.Fatal(err)
	}
	mapping := filepath.Join(t.TempDir(), "mapping.json")
	executeImport(t, base, "import", "match", branch, "--create-unmatched", "--output", mapping)
	planPath := filepath.Join(t.TempDir(), "plan.json")
	original := []byte("retain this existing private plan")
	if err := os.WriteFile(planPath, original, 0600); err != nil {
		t.Fatal(err)
	}
	out, _, err := execute(t, "", append(base, "import", "prepare", branch, "--mapping", mapping, "--output", planPath)...)
	var report resource.Object
	if !errors.Is(err, os.ErrExist) || jsoninput.Decode([]byte(out), &report) != nil || report["ready"] != false || len(resource.List(report["operations"])) != 1 {
		t.Fatal("publication failure lost conversion report", out, err)
	}
	after, err := os.ReadFile(planPath)
	if err != nil || !bytes.Equal(original, after) {
		t.Fatal("preparation overwrote an existing plan", err)
	}
	fresh := filepath.Join(t.TempDir(), "fresh-plan.json")
	raw := executeImport(t, base, "import", "prepare", branch, "--mapping", mapping, "--output", fresh, "--result", "record")
	saved, err := reconcile.Load(t.Context(), fresh)
	if err != nil || saved.Provenance == nil || len(saved.Provenance.Mappings) != 1 || raw.Obj("body").Obj("provenance").Str("sha256") != b.Origin.SHA256 {
		t.Fatal("full result lost the saved plan", raw, err)
	}
	info, err := os.Stat(fresh)
	if err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatal("saved plan is not private", info, err)
	}
	textPlan := filepath.Join(t.TempDir(), "text-plan.json")
	commandText(t, base, []string{"import", "prepare", branch, "--mapping", mapping, "--output", textPlan},
		"Reconciliation plan", textPlan, "Source format:", "Mappings:", "Planned steps (1)")
	if len(mutations(fake.Requests())) != 0 {
		t.Fatal("preparation wrote Gramps records")
	}
}

func TestRootsMagicWitnessImportsAsEventRole(t *testing.T) {
	t.Parallel()
	_, base := recordServer(t)
	file := rootsmagicfake.New(t, `DELETE FROM MediaLinkTable; DELETE FROM MultimediaTable; CREATE TABLE RoleTable(RoleID INTEGER PRIMARY KEY, RoleName TEXT); INSERT INTO RoleTable VALUES(3,'Godparent');
CREATE TABLE WitnessTable(WitnessID INTEGER PRIMARY KEY, EventID INTEGER, PersonID INTEGER, Role INTEGER, IsPrivate INTEGER); INSERT INTO WitnessTable VALUES(1,7,3,3,1);`)
	bundle, mapping := filepath.Join(t.TempDir(), "branch.json"), filepath.Join(t.TempDir(), "matches.json")
	executeImport(t, base, "collection", "extract", file, "--person", "person:1", "--ancestors", "1", "--output", bundle)
	executeImport(t, base, "import", "match", bundle, "--create-unmatched", "--output", mapping)
	out, _, _ := execute(t, "", append(base, "import", "prepare", bundle, "--mapping", mapping, "--dry-run")...)
	var preview resource.Object
	if err := jsoninput.Decode([]byte(out), &preview); err != nil {
		t.Fatal(err, out)
	}
	roles := []string{}
	for _, operation := range resource.List(preview["operations"]) {
		for _, link := range resource.List(operation["event_links"]) {
			if operation.Str("type") == "event" && link.Str("to") == "person:$src_person_3" {
				roles = append(roles, link.Obj("input").Str("role")+" "+fmt.Sprint(link.Obj("input")["private"]))
			}
		}
	}
	if len(roles) != 1 || roles[0] != "Godparent true" || strings.Contains(out, "unsupported_link") || strings.Contains(out, "uninterpreted_table") {
		t.Fatalf("witness did not convert to an event role: %v %s", roles, out)
	}
}
