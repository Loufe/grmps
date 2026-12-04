package contract_test

import (
	"bytes"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/Loufe/grmps/internal/cli"
	"github.com/Loufe/grmps/internal/resource"
)

func TestNativeEventSortingContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	person := s.written(t, "", "people", "create", "--given", "Event owner")
	selected := s.written(t, "", "events", "create", "--type", "Birth", "--date", "1856-04-20", "--to", "person:"+person.Str("handle"), "--primary", "birth")
	earlier := s.written(t, "", "events", "create", "--type", "Residence", "--date", "1800-04-20", "--to", "person:"+person.Str("handle"))
	death := s.written(t, "", "events", "create", "--type", "Death", "--date", "1910-04-20", "--to", "person:"+person.Str("handle"), "--primary", "death")
	s.command(t, "", "events", "attach", selected.Str("handle"), "--to", "person:"+person.Str("handle"), "--role", "Witness")
	source := s.written(t, "", "sources", "create", "--title", "Evidence")
	citation := s.written(t, "", "citations", "create", "--source", source.Str("handle"), "--page", "23")
	link := fmt.Sprintf(`event_ref_list={"match":{"ref":%q,"role":"Primary"},"value":{"private":true,"attribute_list":[{"type":"Detail","value":"Original reference evidence","citation_list":[%q]}]}}`, selected.Str("handle"), citation.Str("handle"))
	s.command(t, "", "people", "edit", person.Str("handle"), "--link-replace", link)
	before := s.stored(t, resource.People, person.Str("handle"))
	sortPerson := []string{"people", "sort-events", person.Str("handle")}
	preview := s.command(t, "", append(slices.Clone(sortPerson), "--dry-run")...)
	if len(resource.List(preview["steps"])) != 1 || !reflect.DeepEqual(before, s.stored(t, resource.People, person.Str("handle"))) {
		t.Fatal("sort preview wrote or lost its step", preview)
	}
	result := s.command(t, "", append(slices.Clone(sortPerson), "--expect", preview.Str("review_hash"), "--result", "diff")...)
	after := s.stored(t, resource.People, person.Str("handle"))
	refs := resource.List(after["event_ref_list"])
	if result["verified"] != true || result["diff_complete"] != true || refs[0].Str("ref") != earlier.Str("handle") || refs[1].Str("ref") != selected.Str("handle") || refs[2].Str("role") != "Witness" || refs[3].Str("ref") != death.Str("handle") || after.Str("birth_ref_index") != "1" || after.Str("death_ref_index") != "3" {
		t.Fatal("native sorting changed vital selections", result, after)
	}
	for _, old := range resource.List(before["event_ref_list"]) {
		if !slicesContainsEventReference(refs, old) {
			t.Fatal("reference metadata changed", old, refs)
		}
	}
	boundary, err := resource.TransactionBoundary(t.Context(), s.client)
	if err != nil {
		t.Fatal(err)
	}
	if noop := s.reviewedOrder(t, sortPerson...); noop.Str("outcome") != "unchanged" {
		t.Fatal("equal event order changed native records", noop)
	}
	if current, err := resource.TransactionBoundary(t.Context(), s.client); err != nil || current != boundary {
		t.Fatal("no-op sort wrote a transaction", err)
	}
	// An imported tree can contain Primary Birth references with an unset index.
	// Sorting must retain that state instead of selecting the first dated Birth.
	initial := resource.Object{"primary_name": map[string]any{"first_name": "Legacy unset"}, "event_ref_list": []any{map[string]any{"ref": selected.Str("handle"), "role": "Primary"}, map[string]any{"ref": earlier.Str("handle"), "role": "Primary"}}}
	body, _ := resource.Encode(initial)
	legacy := s.written(t, string(body), "people", "create", "--input", "@-")
	if s.stored(t, resource.People, legacy.Str("handle")).Str("birth_ref_index") != "-1" {
		t.Fatal("fixture selected a legacy primary")
	}
	var refused, diagnostic bytes.Buffer
	legacyBefore := s.stored(t, resource.People, legacy.Str("handle"))
	if err := cli.Run(t.Context(), "contract-test", append(append([]string{}, s.base...), "people", "sort-events", legacy.Str("handle"), "--dry-run"), cli.Streams{Out: &refused, Err: &diagnostic}, s.env); err == nil {
		t.Fatal("sort selected a legacy unset primary", refused.String())
	}
	if !reflect.DeepEqual(legacyBefore, s.stored(t, resource.People, legacy.Str("handle"))) {
		t.Fatal("refused sort changed legacy state")
	}
	family := s.written(t, "", "families", "create", "--father", person.Str("handle"))
	s.command(t, "", "events", "create", "--type", "Divorce", "--date", "1940-01-01", "--to", "family:"+family.Str("handle"), "--role", "Family")
	marriage := s.written(t, "", "events", "create", "--type", "Marriage", "--date", "1920-01-01", "--to", "family:"+family.Str("handle"), "--role", "Family")
	result = s.reviewedOrder(t, "families", "sort-events", family.Str("handle"))
	if result["verified"] != true || resource.List(s.stored(t, resource.Families, family.Str("handle"))["event_ref_list"])[0].Str("ref") != marriage.Str("handle") {
		t.Fatal("family references were not sorted", result)
	}
	// A sort always reads the events' current dates.
	s.command(t, "", "events", "edit", earlier.Str("handle"), "--date", "2000-01-01")
	s.reviewedOrder(t, append(slices.Clone(sortPerson), "--descending")...)
	descending := s.stored(t, resource.People, person.Str("handle"))
	if refs := resource.List(descending["event_ref_list"]); refs[0].Str("ref") != earlier.Str("handle") || refs[1].Str("ref") != death.Str("handle") || descending.Str("death_ref_index") != "1" {
		t.Fatal("descending sort used a stale date", descending)
	}
}

func (s session) reviewedOrder(t *testing.T, args ...string) resource.Object {
	t.Helper()
	preview := s.command(t, "", append(slices.Clone(args), "--dry-run")...)
	return s.command(t, "", append(slices.Clone(args), "--expect", preview.Str("review_hash"))...)
}

func slicesContainsEventReference(refs []resource.Object, expected resource.Object) bool {
	for _, ref := range refs {
		if reflect.DeepEqual(ref, expected) {
			return true
		}
	}
	return false
}
