package contract_test

import (
	"bytes"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"testing"

	"github.com/Loufe/grmps/internal/cli"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write/reconcile"
)

func TestOrdinaryPersonEditPreservesSortedReferencesAndVitalChoices(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	person := s.written(t, "", "people", "create", "--given", "Subject")
	for _, event := range []struct{ kind, date, primary string }{{"Birth", "1900", ""}, {"Birth", "1901", "birth"}, {"Residence", "1930", ""}, {"Death", "1950", ""}, {"Death", "1960", "death"}} {
		args := []string{"events", "create", "--type", event.kind, "--date", event.date, "--to", "person:" + person.Str("handle")}
		if event.primary != "" {
			args = append(args, "--primary", event.primary)
		} else if event.kind == "Birth" || event.kind == "Death" {
			args = append(args, "--role", "Witness")
		}
		s.command(t, "", args...)
	}
	s.reviewedOrder(t, "people", "sort-events", person.Str("handle"))
	before := s.stored(t, resource.People, person.Str("handle"))
	if before.Str("birth_ref_index") != "1" || before.Str("death_ref_index") != "4" {
		t.Fatal("fixture needs later selected vital references with no competing Primary claim", before)
	}
	// Generic input and typed flags share the ordinary typed person endpoint.
	args := []string{"people", "edit", person.Str("handle"), "--given", "Changed", "--input", `{"primary_name":{"type":"Married Name"}}`, "--attribute", "Reviewed=Yes"}
	preview := s.command(t, "", append(args, "--dry-run")...)
	invariants := resource.List(preview["steps"])[0].Obj("person_invariants")
	if invariants.Str("death_ref_index") != "4" || invariants.Obj("event_references").Str("count") != strconv.Itoa(len(resource.List(before["event_ref_list"]))) || invariants.Obj("event_references")["unchanged"] != true {
		t.Fatal("preview conceals reference/index effects", preview)
	}
	s.command(t, "", args...)
	after := s.stored(t, resource.People, person.Str("handle"))
	if !reflect.DeepEqual(before["event_ref_list"], after["event_ref_list"]) || after.Str("birth_ref_index") != "1" || after.Str("death_ref_index") != "4" || after.Obj("primary_name").Str("type") != "Married Name" || len(resource.List(after["attribute_list"])) != 1 {
		t.Fatal("ordinary edit lost chronology, chosen events or typed changes", after)
	}
	path := filepath.Join(t.TempDir(), "plan.json")
	request, _ := resource.Encode(resource.Object{"operations": []resource.Object{{"type": "person", "ref": person.Str("handle"), "input": resource.Object{"primary_name": resource.Object{"first_name": "Planned"}}}}})
	s.command(t, string(request), "reconcile", "prepare", "--input", "@-", "--output", path)
	s.command(t, "", "reconcile", "apply", path)
	after = s.stored(t, resource.People, person.Str("handle"))
	if !reflect.DeepEqual(before["event_ref_list"], after["event_ref_list"]) || after.Str("birth_ref_index") != "1" || after.Str("death_ref_index") != "4" || after.Obj("primary_name").Str("first_name") != "Planned" {
		t.Fatal("saved name edit changed references or selections", after)
	}
	s.command(t, "", "reconcile", "check", path)
	if again := s.command(t, "", "reconcile", "apply", path); again.Str("outcome") != "unchanged" {
		t.Fatal("saved edit was repeated", again)
	}
	// A committed write with a lost response is resolved by reading its
	// target, without resending the transaction.
	observed, observer := observeNativeMutationEffects(t, s)
	path = filepath.Join(t.TempDir(), "lost-response.json")
	request, _ = resource.Encode(resource.Object{"operations": []resource.Object{{"type": "person", "ref": person.Str("handle"), "input": resource.Object{"primary_name": resource.Object{"first_name": "Recovered"}}}}})
	observed.command(t, string(request), "reconcile", "prepare", "--input", "@-", "--output", path)
	observer.mu.Lock()
	observer.loseNextNativeResponse = true
	observer.mu.Unlock()
	observed.command(t, "", "reconcile", "apply", path)
	observer.mu.Lock()
	writes := observer.writes
	observer.mu.Unlock()
	plan, err := reconcile.Load(t.Context(), path)
	if err != nil || plan.Pending != nil || plan.Completed != len(plan.Steps) {
		t.Fatal("lost native response was not resolved by reading its target", plan, err)
	}
	after = s.stored(t, resource.People, person.Str("handle"))
	if writes != 1 || after.Obj("primary_name").Str("first_name") != "Recovered" || after.Str("birth_ref_index") != "1" || after.Str("death_ref_index") != "4" || !reflect.DeepEqual(before["event_ref_list"], after["event_ref_list"]) {
		t.Fatal("recovery resent the native edit or changed its invariants", writes, after)
	}
}

func TestPersonEditsAndSortRefuseUnsupportedNativeSelections(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	early := s.written(t, "", "events", "create", "--type", "Birth", "--date", "1900")
	middle := s.written(t, "", "events", "create", "--type", "Birth", "--date", "1901")
	late := s.written(t, "", "events", "create", "--type", "Birth", "--date", "1902")
	for _, index := range []int{-1, 1} {
		t.Run(strconv.Itoa(index), func(t *testing.T) {
			person := nativeMergePersonFixture(t, s, []any{map[string]any{"ref": late.Str("handle"), "role": "Primary"}, map[string]any{"ref": middle.Str("handle"), "role": "Primary"}, map[string]any{"ref": early.Str("handle"), "role": "Primary"}}, index, -1)
			before := s.stored(t, resource.People, person.Str("handle"))
			boundary, err := resource.TransactionBoundary(t.Context(), s.client)
			if err != nil {
				t.Fatal(err)
			}
			for _, command := range [][]string{{"people", "edit", person.Str("handle"), "--given", "Changed"}, {"people", "sort-events", person.Str("handle"), "--dry-run"}} {
				var out, diagnostic bytes.Buffer
				if err := cli.Run(t.Context(), "contract-test", append(slices.Clone(s.base), command...), cli.Streams{Out: &out, Err: &diagnostic}, s.env); err == nil {
					t.Fatal("unsupported choice changed through typed endpoint", out.String())
				}
			}
			current, err := resource.TransactionBoundary(t.Context(), s.client)
			if err != nil || current != boundary || !reflect.DeepEqual(before, s.stored(t, resource.People, person.Str("handle"))) {
				t.Fatal("refused operation changed native data", err)
			}
		})
	}
}
