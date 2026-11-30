package contract_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/importplan"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write/reconcile"
)

type gedcomDateClaim struct {
	name, raw, dateval          string
	calendar, modifier, quality int
	issue                       string
}

func TestGEDCOMDateImportContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	cases := []gedcomDateClaim{
		{"Julian leap day", "@#DJULIAN@ 29 FEB 1700", `[29,2,1700,false]`, 1, 0, 0, ""},
		{"Hebrew partial", "ABT @#DHEBREW@ TSH 5784", `[0,1,5784,false]`, 2, 3, 0, ""},
		{"French complementary day", "@#DFRENCH R@ 6 COMP 3", `[6,13,3,false]`, 3, 0, 0, ""},
		{"Dual year", "21 FEB 1699/00", `[21,2,1700,true]`, 1, 0, 0, ""},
		{"Before common era", "15 MAR 44 BC", `[15,3,-44,false]`, 0, 0, 0, ""},
		{"Interpreted", "INT 1850 (about eighteen fifty)", `[0,0,1850,false]`, 0, 0, 2, "INT represented as calculated"},
		{"Julian span", "FROM @#DJULIAN@ 1700 TO @#DJULIAN@ FEB 1701", `[0,0,1700,false,0,2,1701,false]`, 1, 5, 0, ""},
		{"Mixed calendar", "BET @#DJULIAN@ 1700 AND 1701", `[0,0,0,false]`, 0, 6, 0, "mixed GEDCOM calendars"},
	}
	var ged strings.Builder
	ged.WriteString("0 HEAD\n1 GEDC\n2 VERS 5.5.1\n1 CHAR UTF-8\n0 @I1@ INDI\n1 NAME Calendar /Example/\n")
	for _, tc := range cases {
		fmt.Fprintf(&ged, "1 RESI %s\n2 DATE %s\n", tc.name, tc.raw)
	}
	ged.WriteString("0 TRLR\n")
	dir := t.TempDir()
	input, bundlePath := filepath.Join(dir, "dates.ged"), filepath.Join(dir, "bundle.json")
	if err := os.WriteFile(input, []byte(ged.String()), 0600); err != nil {
		t.Fatal(err)
	}
	s.command(t, "", "collection", "extract", input, "--person", "person:@I1@", "--output", bundlePath)
	bundle, err := collection.LoadBundle(t.Context(), bundlePath)
	if err != nil {
		t.Fatal(err)
	}
	refs := map[string]string{}
	for _, record := range bundle.Records {
		if record.Kind == "event" {
			refs[record.Event.Description] = record.Ref
		}
	}
	if len(refs) != len(cases) {
		t.Fatal("date claims were omitted from the bundle", refs)
	}
	mappingPath, planPath := filepath.Join(dir, "mapping.json"), filepath.Join(dir, "plan.json")
	s.command(t, "", "import", "match", bundlePath, "--create-unmatched", "--output", mappingPath)
	mapping, err := importplan.LoadMapping(t.Context(), mappingPath)
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := importplan.Prepare(t.Context(), s.client, bundle, mapping, importplan.PrepareOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(prepared.Issues) != 2 || prepared.ValidateReview(nil) == nil {
		t.Fatal("lossy date conversions did not require review", prepared.Issues)
	}
	args := []string{"import", "prepare", bundlePath, "--mapping", mappingPath, "--output", planPath}
	for _, tc := range cases {
		if tc.issue == "" {
			continue
		}
		found := false
		for _, issue := range prepared.Issues {
			if issue.Code == "date" && issue.Source == refs[tc.name] && strings.Contains(issue.Message, tc.issue) {
				found = true
				args = append(args, "--accept-omission", issue.Key())
			}
		}
		if !found {
			t.Fatalf("missing %s conversion diagnostic: %v", tc.name, prepared.Issues)
		}
	}
	s.command(t, "", args...)
	s.command(t, "", "reconcile", "apply", planPath)
	s.command(t, "", "reconcile", "check", planPath)
	plan, err := reconcile.Load(t.Context(), planPath)
	if err != nil || plan.Provenance == nil || plan.Provenance.Baseline == nil {
		t.Fatal("source provenance was not retained", err)
	}
	baseline, err := plan.Provenance.Baseline.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ref := refs[tc.name]
			source, err := baseline.Get(ref)
			if err != nil || source.Date == nil || source.Date.Raw != tc.raw {
				t.Fatal("original GEDCOM date was lost from import provenance", source, err)
			}
			date := s.stored(t, resource.Events, plan.Results[importplan.OperationKey(ref)].Handle).Obj("date")
			assertImportedGEDCOMDate(t, date, tc)
		})
	}
}

func assertImportedGEDCOMDate(t *testing.T, date resource.Object, claim gedcomDateClaim) {
	t.Helper()
	dateval, err := json.Marshal(date["dateval"])
	if err != nil || string(dateval) != claim.dateval || date.Str("calendar") != fmt.Sprint(claim.calendar) || date.Str("modifier") != fmt.Sprint(claim.modifier) || date.Str("quality") != fmt.Sprint(claim.quality) {
		t.Fatal("native date conversion did not survive import", date, err)
	}
	if claim.issue != "" && date.Str("text") != claim.raw {
		t.Fatal("approximation or unsupported expression lost its original text", date)
	}
}
