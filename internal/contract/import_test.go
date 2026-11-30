package contract_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/cli"
	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/config"
	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/importplan"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/rootsmagicfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/write/reconcile"
)

func TestCompetingBirthImportContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	db := rootsmagicfake.New(t, `UPDATE ChildTable SET RelMother=0;
INSERT INTO EventTable VALUES(10,1,0,1,8,0,'D.+18810000..+00000000..',0,'Alternate birth','');`)
	root := t.TempDir()
	for _, folder := range []string{"scans", "other"} {
		if err := os.Mkdir(filepath.Join(root, folder), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, folder, "page.jpg"), []byte("original evidence"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	branch := filepath.Join(t.TempDir(), "branch.json")
	s.command(t, "", "collection", "extract", db, "--person", "person:1", "--ancestors", "1", "--media-root", root, "--output", branch)
	mapping := filepath.Join(t.TempDir(), "matches.json")
	s.command(t, "", "import", "match", branch, "--create-unmatched", "--output", mapping)
	planPath := filepath.Join(t.TempDir(), "plan.json")
	s.command(t, "", "import", "prepare", branch, "--mapping", mapping, "--accept-omission", "primary_birth:person:1", "--output", planPath)
	s.command(t, "", "reconcile", "check", planPath)
	s.command(t, "", "reconcile", "apply", planPath)
	plan, err := reconcile.Load(t.Context(), planPath)
	if err != nil {
		t.Fatal(err)
	}
	person := s.stored(t, resource.People, plan.Results["src_person_1"].Handle)
	refs := resource.List(person["event_ref_list"])
	if person.Str("birth_ref_index") != "-1" || len(refs) != 2 || refs[0].Str("ref") != plan.Results["src_event_7"].Handle || refs[1].Str("ref") != plan.Results["src_event_10"].Handle {
		t.Fatal("acknowledged ambiguity selected or lost a birth claim", person)
	}
	s.command(t, "", "reconcile", "check", planPath)
	if repeated := s.command(t, "", "reconcile", "apply", planPath); repeated.Str("outcome") != "unchanged" {
		t.Fatal("repeat import changed competing claims", repeated)
	}
}

func TestLaterExportReviewContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	identities := `UPDATE ChildTable SET RelMother=0;
INSERT INTO AncestryTable VALUES(2,0,2,'101:1030:200','200'),(3,0,3,'102:1030:200','200');`
	root := t.TempDir()
	for _, folder := range []string{"scans", "other"} {
		if err := os.Mkdir(filepath.Join(root, folder), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, folder, "page.jpg"), []byte("contract original evidence"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	firstPlan, prior := reviewedInitialExport(t, s, root, identities)
	birth := prior.Results["src_event_7"].Handle
	s.command(t, "", "events", "edit", birth, "--date", "1882", "--description", "Later research")
	secondDB := rootsmagicfake.New(t, identities, rootsmagicfake.TreeShareSupportingFixture, "UPDATE EventTable SET Date='D.+18810000..+00000000..' WHERE EventID=7;")
	second := filepath.Join(t.TempDir(), "second.json")
	s.command(t, "", "collection", "extract", secondDB, "--person", "person:1", "--ancestors", "1", "--media-root", root, "--output", second)
	var output, diagnostics bytes.Buffer
	args := append(slices.Clone(s.base), "import", "diff", second, "--mapping", firstPlan)
	if err := cli.Run(t.Context(), "contract-test", args, cli.Streams{In: strings.NewReader(""), Out: &output, Err: &diagnostics}, s.env); err == nil {
		t.Fatal("unreviewed native correction returned success")
	}
	var report resource.Object
	if err := jsoninput.Decode(output.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, change := range resource.List(report.Obj("comparison")["changes"]) {
		if change.Str("key") == "possible_replacement:event:7" {
			found = len(resource.List(change["source_changes"])) > 0 && len(resource.List(change["target_changes"])) > 0
		}
	}
	if !found {
		t.Fatal("native correction/live research comparison missing", report)
	}
	mapping := filepath.Join(t.TempDir(), "second-matches.json")
	s.command(t, "", "import", "match", second, "--mapping", firstPlan, "--output", mapping)
	m, err := importplan.LoadMapping(t.Context(), mapping)
	if err != nil {
		t.Fatal(err)
	}
	// Review reuse of the same citation and original image while adding the
	// corrected source date as an alternate claim to the existing person.
	for i := range m.Records {
		if m.Records[i].Source == "citation:30" || m.Records[i].Source == "media:40" {
			if len(m.Records[i].ReuseCandidates) != 1 || m.Records[i].ReuseCandidates[0].Handle != prior.Results[importplan.OperationKey(m.Records[i].Source)].Handle || !m.Records[i].ReuseCandidates[0].ReuseAllowed || len(resource.List(m.Records[i].ReuseCandidates[0].Context["owners"])) == 0 {
				t.Fatal("native contextual reuse proposal missing", m.Records[i])
			}
			m.Records[i].Action, m.Records[i].Ref = "existing", prior.Results[importplan.OperationKey(m.Records[i].Source)].Handle
		}
	}
	data, _ := json.Marshal(m)
	if err := os.WriteFile(mapping, data, 0600); err != nil {
		t.Fatal(err)
	}
	planPath := filepath.Join(t.TempDir(), "second-plan.json")
	s.command(t, "", "import", "prepare", second, "--mapping", mapping, "--accept-change", "possible_replacement:event:7", "--output", planPath)
	s.command(t, "", "reconcile", "check", planPath)
	s.command(t, "", "reconcile", "apply", planPath)
	person := s.stored(t, resource.People, prior.Results["src_person_1"].Handle)
	if dates.DateText(s.stored(t, resource.Events, birth).Obj("date")) != "1882" || person.Str("birth_ref_index") != "0" || len(resource.List(person["event_ref_list"])) != 2 {
		t.Fatal("native source alternate overwrote research", person)
	}
	updated, err := reconcile.Load(t.Context(), planPath)
	if err != nil || len(updated.Uploads) != 0 {
		t.Fatal("reviewed original was reuploaded", err)
	}
	repeatedMapping := filepath.Join(t.TempDir(), "repeat-matches.json")
	s.command(t, "", "import", "match", second, "--mapping", planPath, "--output", repeatedMapping)
	repeatedPath := filepath.Join(t.TempDir(), "repeat-plan.json")
	s.command(t, "", "import", "prepare", second, "--mapping", repeatedMapping, "--output", repeatedPath)
	repeated, err := reconcile.Load(t.Context(), repeatedPath)
	if err != nil || len(repeated.Steps)+len(repeated.Families)+len(repeated.Uploads) != 0 {
		t.Fatal("native reviewed update duplicated on repeat", err)
	}
}

func TestSelectiveImportContract(t *testing.T) {
	requireContract(t)
	original := startServer(t)
	target, _ := url.Parse(original.base[1])
	reverse := httputil.NewSingleHostReverseProxy(target)
	var failFamily atomic.Bool
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "PUT" && strings.HasPrefix(r.URL.Path, "/api/families/") && failFamily.Swap(false) {
			recorder := httptest.NewRecorder()
			reverse.ServeHTTP(recorder, r)
			if recorder.Code != 200 {
				t.Errorf("family fault was not after commit: status %d", recorder.Code)
			}
			http.Error(w, "lost after commit", 500)
			return
		}
		reverse.ServeHTTP(w, r)
	}))
	defer proxy.Close()
	s := importSessionThroughProxy(t, original, proxy.URL)
	existing := s.written(t, "", "people", "create", "--given", "Alice", "--surname", "Example", "--gender", "unknown")
	db := rootsmagicfake.New(t, selectiveImportFacts, rootsmagicfake.RepositoryFixture, rootsmagicfake.TreeShareSupportingFixture)
	root := t.TempDir()
	for _, folder := range []string{"scans", "other"} {
		testcheck.Require(t).Error(os.Mkdir(filepath.Join(root, folder), 0700))
		if err := os.WriteFile(filepath.Join(root, folder, "page.jpg"), []byte("original contract evidence\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	branch := filepath.Join(t.TempDir(), "branch.json")
	s.command(t, "", "collection", "extract", db, "--person", "person:1", "--ancestors", "1", "--media-root", root, "--output", branch)
	mapping := filepath.Join(t.TempDir(), "matches.json")
	s.command(t, "", "import", "match", branch, "--create-unmatched", "--output", mapping)
	m, err := importplan.LoadMapping(t.Context(), mapping)
	if err != nil {
		t.Fatal(err)
	}
	for i := range m.Records {
		if m.Records[i].Source == "person:1" {
			if len(m.Records[i].Candidates) != 1 || m.Records[i].Action != "unresolved" {
				t.Fatal("candidate merged automatically")
			}
			m.Records[i].Action = "existing"
			m.Records[i].Ref = existing.Str("handle")
		}
	}
	data, _ := json.Marshal(m)
	testcheck.Require(t).Error(os.WriteFile(mapping, data, 0600))
	planPath := filepath.Join(t.TempDir(), "plan.json")
	s.command(t, "", "import", "prepare", branch, "--mapping", mapping, "--accept-omission", "unconverted:repository:50", "--output", planPath)
	s.command(t, "", "reconcile", "check", planPath)
	// One read must establish the committed family write after its response is lost.
	failFamily.Store(true)
	s.command(t, "", "reconcile", "apply", planPath)
	if failFamily.Load() {
		t.Fatal("import plan did not write a family")
	}
	plan, err := reconcile.Load(t.Context(), planPath)
	if err != nil {
		t.Fatal(err)
	}
	assertNativeImportedEvidence(t, s, plan, existing.Str("handle"))
	s.command(t, "", "reconcile", "check", planPath)
	repeated := s.command(t, "", "reconcile", "apply", planPath)
	if repeated.Str("outcome") != "unchanged" {
		t.Fatal("repeat wrote", repeated)
	}
	second := filepath.Join(t.TempDir(), "second-matches.json")
	s.command(t, "", "import", "match", branch, "--mapping", planPath, "--output", second)
	secondPlan := filepath.Join(t.TempDir(), "second-plan.json")
	s.command(t, "", "import", "prepare", branch, "--mapping", second, "--output", secondPlan)
	noops, err := reconcile.Load(t.Context(), secondPlan)
	if err != nil || len(noops.Steps) != 0 || len(noops.Families) != 0 || len(noops.Uploads) != 0 {
		t.Fatalf("verified branch re-import duplicated data: %v", err)
	}
	checkExpandedNativeImportRecovery(t, s, root, planPath, plan, &failFamily)
	checkIndependentGEDCOMBranchImport(t, s, root)
	b, err := collection.LoadBundle(t.Context(), branch)
	if err != nil || len(b.Selected) != 3 {
		t.Fatal("source bundle changed", err)
	}
}

const selectiveImportFacts = `UPDATE ChildTable SET RelMother=0;
INSERT INTO FactTypeTable VALUES(3,'Death');
	INSERT INTO EventTable VALUES(10,3,0,1,8,0,'D.+19500000..+00000000..',0,'Death details','');
UPDATE EventTable SET Date='D-+19100000..+19160000..' WHERE EventID=9;
INSERT INTO FactTypeTable VALUES(4,'Burial');
INSERT INTO EventTable VALUES(11,4,0,1,8,0,'D.+00001106..+00000000..',0,'Burial details','');`

func assertNativeImportedEvidence(t *testing.T, s session, plan planmodel.Reconciliation, personHandle string) {
	t.Helper()
	family := s.stored(t, resource.Families, plan.Results["src_family_5"].Handle)
	person := s.stored(t, resource.People, personHandle)
	if len(resource.List(family["child_ref_list"])) != 1 || !slices.Contains(person["parent_family_list"].([]any), any(family.Str("handle"))) || person.Str("gender") != "2" {
		t.Fatal("family links or existing facts lost", family, person)
	}
	refs := resource.List(person["event_ref_list"])
	if person.Str("birth_ref_index") != "0" || person.Str("death_ref_index") != "1" || len(refs) != 3 || refs[0].Str("ref") != plan.Results["src_event_7"].Handle || refs[1].Str("ref") != plan.Results["src_event_10"].Handle {
		t.Fatal("native unflagged birth/death selections lost", person)
	}
	citation := s.stored(t, resource.Citations, plan.Results["src_citation_30"].Handle)
	refs = resource.List(citation["media_list"])
	if citation.Str("page") != "42" || len(refs) != 1 || refs[0].Str("ref") != plan.Results["src_media_40"].Handle {
		t.Fatal("citation media ownership lost", citation)
	}
	for key, want := range map[string]string{"src_citation_30": "900:9000:200", "src_media_40": "opaque-media-key"} {
		noteHandle := plan.Results[key+"_evidence"].Handle
		text := s.stored(t, resource.Notes, noteHandle).Obj("text").Str("string")
		if !strings.Contains(text, "RootsMagic TreeShare anID: "+want) {
			t.Fatal("TreeShare key did not survive native readback", key, text)
		}
		kind := resource.Citations
		if key == "src_media_40" {
			kind = resource.Media
		}
		owner := s.stored(t, kind, plan.Results[key].Handle)
		if !strings.Contains(fmt.Sprint(owner["note_list"]), noteHandle) {
			t.Fatal("TreeShare note lost its native owner", key, owner)
		}
	}
	repository := s.stored(t, resource.Repositories, plan.Results["src_repository_50"].Handle)
	source := s.stored(t, resource.Sources, plan.Results["src_source_20"].Handle)
	repoRefs := resource.List(source["reporef_list"])
	addresses := resource.List(repository["address_list"])
	urls := resource.List(repository["urls"])
	if repository.Str("name") != "Example archive" || len(repoRefs) != 1 || repoRefs[0].Str("ref") != repository.Str("handle") || len(addresses) != 1 || addresses[0].Str("street") != "First street\nSecond line" || addresses[0].Str("phone") != "111; 222" || len(urls) != 2 || urls[1].Str("path") != "mailto:archive@example.invalid" {
		t.Fatal("native repository/contact data did not survive readback", repository, source)
	}
	for key, want := range map[string]string{"src_event_9": "between 1910 and 1916", "src_event_11": "--11-06"} {
		event := s.stored(t, resource.Events, plan.Results[key].Handle)
		if dates.DateText(event.Obj("date")) != want {
			t.Fatal("native partial/range date changed on the server", event)
		}
	}
}

func checkExpandedNativeImportRecovery(t *testing.T, s session, root, planPath string, plan planmodel.Reconciliation, failFamily *atomic.Bool) {
	t.Helper()
	largerDB := rootsmagicfake.New(t, selectiveImportFacts, rootsmagicfake.RepositoryFixture, rootsmagicfake.TreeShareSupportingFixture, `
INSERT INTO PersonTable VALUES(4,0,'uuid-4',''),(5,1,'uuid-5',''),(6,1,'uuid-6',''),(7,0,'uuid-7','');
INSERT INTO NameTable VALUES(41,4,'Full sibling','Example','','','',0,1,1882,1960,''),(51,5,'Half sibling','Example','','','',0,1,1890,1970,''),(61,6,'Other parent','Example','','','',0,1,1860,1930,''),(71,7,'Grandparent','Example','','','',0,1,1820,1890,'');
INSERT INTO FamilyTable VALUES(6,2,6,''),(7,7,0,'');
INSERT INTO ChildTable VALUES(2,4,5,0,0,1),(3,5,6,0,0,0),(4,2,7,0,0,0);`)
	largerBundle := filepath.Join(t.TempDir(), "larger-branch.json")
	s.command(t, "", "collection", "extract", largerDB, "--person", "person:1", "--ancestors", "2", "--siblings", "--include-spouses", "--media-root", root, "--output", largerBundle)
	largerMapping := filepath.Join(t.TempDir(), "larger-matches.json")
	s.command(t, "", "import", "match", largerBundle, "--mapping", planPath, "--create-unmatched", "--output", largerMapping)
	largeMatches, err := importplan.LoadMapping(t.Context(), largerMapping)
	if err != nil {
		t.Fatal(err)
	}
	// IDs from a changed export cannot independently establish identity; review overlapping native records explicitly.
	for i := range largeMatches.Records {
		match := &largeMatches.Records[i]
		if known, ok := plan.Results[importplan.OperationKey(match.Source)]; ok {
			match.Action, match.Ref = "existing", known.Handle
		} else if match.Source == "family:6" {
			// The reviewed half-sibling family shares a parent with family 5.
			match.FamilyChoice = "create"
		}
	}
	data, err := json.Marshal(largeMatches)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(largerMapping, data, 0600); err != nil {
		t.Fatal(err)
	}
	largerPlanPath := filepath.Join(t.TempDir(), "larger-plan.json")
	s.command(t, "", "import", "prepare", largerBundle, "--mapping", largerMapping, "--output", largerPlanPath)
	failFamily.Store(true)
	s.command(t, "", "reconcile", "apply", largerPlanPath)
	if failFamily.Load() {
		t.Fatal("larger branch did not exercise a lost family response")
	}
	largePlan, err := reconcile.Load(t.Context(), largerPlanPath)
	if err != nil {
		t.Fatal(err)
	}
	parent := s.stored(t, resource.People, largePlan.Results["src_person_2"].Handle)
	if len(parent["family_list"].([]any)) != 2 || len(parent["parent_family_list"].([]any)) != 1 {
		t.Fatal("larger branch lost shared-parent or grandparent links", parent)
	}
	family := s.stored(t, resource.Families, largePlan.Results["src_family_5"].Handle)
	if len(resource.List(family["child_ref_list"])) != 2 || len(largePlan.Uploads) != 0 {
		t.Fatal("larger branch duplicated original media or lost sibling", family)
	}
	s.command(t, "", "reconcile", "check", largerPlanPath)
	if repeated := s.command(t, "", "reconcile", "apply", largerPlanPath); repeated.Str("outcome") != "unchanged" {
		t.Fatal("larger branch reapplied writes", repeated)
	}
	largeSource, err := collection.LoadBundle(t.Context(), largerBundle)
	if err != nil || len(largeSource.Selected) != 7 {
		t.Fatal("larger branch selection incomplete", err)
	}
}

func checkIndependentGEDCOMBranchImport(t *testing.T, s session, root string) {
	t.Helper()
	// A distinct surname avoids identity review against the earlier Example family.
	ged := filepath.Join(t.TempDir(), "sibling.ged")
	gedText := `0 HEAD
1 GEDC
2 VERS 7.0
0 @I1@ INDI
1 NAME GED Child /Gedbranch/
2 NOTE Name evidence
1 SEX F
1 BIRT
2 DATE ABT 1880
2 PLAC GED Town, GED County, GED Country
3 MAP
4 LATI N45.1234567890123456789
4 LONG W75.25
2 SOUR @S1@
3 PAGE 42
3 OBJE @M1@
1 FAMC @F1@
0 @I2@ INDI
1 NAME GED Parent /Gedbranch/
1 SEX M
1 RESI
2 PLAC GED Town, GED County, GED Country
0 @F1@ FAM
1 HUSB @I2@
1 CHIL @I1@
0 @S1@ SOUR
1 TITL GED Register
1 REPO @R1@
2 CALN Book 3
3 MEDI Book
0 @R1@ REPO
1 NAME GED Archive
0 @M1@ OBJE
1 FILE scans/page.jpg
2 TITL GED Scan
0 TRLR
`
	if err := os.WriteFile(ged, []byte(gedText), 0600); err != nil {
		t.Fatal(err)
	}
	gb := filepath.Join(t.TempDir(), "ged-branch.json")
	s.command(t, "", "collection", "extract", ged, "--person", "person:@I1@", "--ancestors", "1", "--media-root", root, "--output", gb)
	gm := filepath.Join(t.TempDir(), "ged-matches.json")
	s.command(t, "", "import", "match", gb, "--create-unmatched", "--output", gm)
	gp := filepath.Join(t.TempDir(), "ged-plan.json")
	s.command(t, "", "import", "prepare", gb, "--mapping", gm, "--output", gp)
	var output, diagnostics bytes.Buffer
	if err := cli.Run(t.Context(), "contract-test", append(slices.Clone(s.base), "reconcile", "apply", gp), cli.Streams{In: strings.NewReader(""), Out: &output, Err: &diagnostics}, s.env); err != nil {
		failed, _ := reconcile.Load(t.Context(), gp)
		actual := s.stored(t, resource.Families, failed.Results[importplan.OperationKey("family:@F1@")].Handle)
		t.Fatalf("GEDCOM apply: %v; planned family %v; actual family %v", err, failed.Families, actual)
	}
	gedPlan, err := reconcile.Load(t.Context(), gp)
	if err != nil {
		t.Fatal(err)
	}
	gedPerson := s.stored(t, resource.People, gedPlan.Results[importplan.OperationKey("person:@I1@")].Handle)
	if len(gedPerson.Obj("primary_name")["note_list"].([]any)) != 1 || len(gedPerson["parent_family_list"].([]any)) != 1 {
		t.Fatal("GEDCOM name notes or parentage lost")
	}
	gedBirth := s.stored(t, resource.Events, resource.List(gedPerson["event_ref_list"])[0].Str("ref"))
	gedParent := s.stored(t, resource.People, gedPlan.Results[importplan.OperationKey("person:@I2@")].Handle)
	gedResidence := s.stored(t, resource.Events, resource.List(gedParent["event_ref_list"])[0].Str("ref"))
	town := s.stored(t, resource.Places, gedBirth.Str("place"))
	county := s.stored(t, resource.Places, resource.List(town["placeref_list"])[0].Str("ref"))
	country := s.stored(t, resource.Places, resource.List(county["placeref_list"])[0].Str("ref"))
	if gedResidence.Str("place") != town.Str("handle") || town.Obj("name").Str("value") != "GED Town" || county.Obj("name").Str("value") != "GED County" || country.Obj("name").Str("value") != "GED Country" || town.Str("lat") != "45.1234567890123456789" || town.Str("long") != "-75.25" {
		t.Fatal("GEDCOM native place identity, hierarchy or coordinate precision lost", town, county, country)
	}
	s.command(t, "", "reconcile", "check", gp)
}

func importSessionThroughProxy(t *testing.T, original session, proxyURL string) session {
	t.Helper()
	s := original
	s.base = slices.Clone(original.base)
	s.base[1] = proxyURL
	s.control(t, proxyURL, 30*time.Second, *original.tokens)
	cfg, err := config.Load(t.Context(), s.base[3])
	if err != nil {
		t.Fatal(err)
	}
	cfg.URL = proxyURL + "/api/"
	if err := config.Save(s.base[3], cfg); err != nil {
		t.Fatal(err)
	}
	return s
}

func reviewedInitialExport(t *testing.T, s session, root, identities string) (string, planmodel.Reconciliation) {
	t.Helper()
	firstDB := rootsmagicfake.New(t, identities, rootsmagicfake.TreeShareSupportingFixture)
	first := filepath.Join(t.TempDir(), "first.json")
	s.command(t, "", "collection", "extract", firstDB, "--person", "person:1", "--ancestors", "1", "--media-root", root, "--output", first)
	firstMapping := filepath.Join(t.TempDir(), "first-matches.json")
	s.command(t, "", "import", "match", first, "--create-unmatched", "--output", firstMapping)
	firstPlan := filepath.Join(t.TempDir(), "first-plan.json")
	s.command(t, "", "import", "prepare", first, "--mapping", firstMapping, "--output", firstPlan)
	s.command(t, "", "reconcile", "apply", firstPlan)
	prior, err := reconcile.Load(t.Context(), firstPlan)
	if err != nil {
		t.Fatal(err)
	}
	return firstPlan, prior
}
