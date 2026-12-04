package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/Loufe/grmps/internal/audit"
	"github.com/Loufe/grmps/internal/jsoninput"
)

func TestAuditPlansImportDateBatchesFromFreshBacklinks(t *testing.T) {
	t.Parallel()
	fake, base := auditServer(t, false)
	for id := 1; id <= 8; id++ {
		metadata := ""
		if id == 8 {
			metadata = `,"tag_list":["tag"]`
		}
		fake.SeedJSON(t, "notes", fmt.Sprintf(`{"handle":"n%d","gramps_id":"N%d","type":"General","text":{"string":"Original date: 21 AUG 1862","tags":[]}%s}`, id, id, metadata))
	}
	fake.SeedJSON(t, "notes", `{"handle":"link","gramps_id":"N9","type":"General","text":{"string":"Import note","tags":[{"name":"link","value":"gramps://Note/handle/n5","ranges":[[0,11]]}]}}`)
	structured := `{"dateval":[21,8,1862,false]}`
	seed := func(id int, date, links string) {
		fake.SeedJSON(t, "events", fmt.Sprintf(`{"handle":"e%d","gramps_id":"E%d","type":"Birth","date":%s,"note_list":[%s]}`, id, id, date, links))
	}
	seed(1, structured, `"n1","n2"`)
	seed(2, structured, `"n3"`)
	seed(3, `{"modifier":6,"text":"1862-08-21"}`, `"n4"`)
	seed(4, structured, `"n5"`)
	seed(5, structured, `"n6","n6"`)
	for id := 6; id < 9; id++ {
		seed(id, structured, `"n7"`)
	}
	seed(9, structured, `"n8"`)
	path := filepath.Join(t.TempDir(), "plan.json")
	out, _, err := execute(t, "", append(slices.Clone(base), "audit", "plan-import-dates", "--all", "--max-record-changes", "3", "--save", path)...)
	if err != nil {
		t.Fatal(out, err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var plan audit.ImportDatePlan
	if err := jsoninput.Decode(body, &plan); err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for _, finding := range plan.Records {
		ids[finding.Records[0].GrampsID] = finding.ID
	}
	wantExceptions := map[string][]string{
		"differs_from_owner_date": {ids["N4"]}, "other_owner": {ids["N5"]}, "repeated_owner_link": {ids["N6"]},
		"exceeds_record_change_limit": {ids["N7"]}, "note_metadata": {ids["N8"]},
	}
	if plan.Eligible != 3 || plan.RecordChanges != 5 || len(plan.Batches) != 2 || !reflect.DeepEqual(plan.Exceptions, wantExceptions) {
		t.Fatal(plan.Eligible, plan.RecordChanges, plan.Batches, plan.Exceptions, wantExceptions)
	}
	first := plan.Batches[0]
	if first.RecordChanges != 3 || !slices.Equal(slices.Sorted(slices.Values(first.FindingIDs)), slices.Sorted(slices.Values([]string{ids["N1"], ids["N2"]}))) || !slices.Equal(plan.Batches[1].FindingIDs, []string{ids["N3"]}) {
		t.Fatal(plan.Batches, ids)
	}
	preview := executeImport(t, base, "notes", "delete", "--findings", "@"+path, "--finding", first.FindingIDs[0], "--finding", first.FindingIDs[1], "--dry-run")
	if preview["can_apply"] != true || preview.Str("record_changes") != "3" || len(mutations(fake.Requests())) != 0 {
		t.Fatal(preview, mutations(fake.Requests()))
	}
}
