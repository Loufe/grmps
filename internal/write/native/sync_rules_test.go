package native

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

// syncRecords decodes "TYPE JSON" records; a second JSON object after a tab
// overrides fields of the first.
func syncRecords(t *testing.T, records ...string) map[string]resource.RecordSnapshot {
	t.Helper()
	snapshots := map[string]resource.RecordSnapshot{}
	for _, text := range records {
		kind, body, _ := strings.Cut(text, " ")
		base, extra, _ := strings.Cut(body, "\t")
		var record, overrides resource.Object
		if err := jsoninput.Decode([]byte(base), &record); err != nil {
			t.Fatal(err)
		}
		if extra != "" {
			if err := jsoninput.Decode([]byte(extra), &overrides); err != nil {
				t.Fatal(err)
			}
			maps.Copy(record, overrides)
		}
		var typ resource.Type
		if err := typ.UnmarshalText([]byte(kind)); err != nil {
			t.Fatal(err)
		}
		snapshots[kind+"/"+record.Str("handle")] = resource.RecordSnapshot{Type: typ, Record: record}
	}
	return snapshots
}

func TestNativeSyncRules(t *testing.T) {
	person := func(handle, id, extra string) string {
		return `people {"handle":"` + handle + `","gramps_id":"` + id + `","event_ref_list":[],"family_list":[],"parent_family_list":[]}` + "\t{" + strings.TrimPrefix(extra, ",") + "}"
	}
	family := func(handle, id, extra string) string {
		return `families {"handle":"` + handle + `","gramps_id":"` + id + `","child_ref_list":[]}` + "\t{" + strings.TrimPrefix(extra, ",") + "}"
	}
	for _, rule := range []struct {
		name  string
		check nativeSyncRule
		cases []struct {
			name, failure string
			records       []string
		}
	}{
		{"gramps IDs", checkSyncGrampsIDs, []struct {
			name, failure string
			records       []string
		}{
			{"unique per type", "", []string{person("p1", "I1", ""), family("f1", "I1", ""), `tags {"handle":"t1","name":"ToDo"}`}},
			{"missing", "requires a Gramps ID on people/p2", []string{person("p1", "I1", ""), person("p2", "", ""), person("p3", "", "")}},
			{"duplicate", "duplicates Gramps ID people/I1 between people/a and people/b", []string{person("b", "I1", ""), person("a", "I1", "")}},
		}},
		{"references", checkSyncReferences, []struct {
			name, failure string
			records       []string
		}{
			{"resolved", "", []string{`notes {"handle":"n1","gramps_id":"N1"}`, person("p1", "I1", `,"note_list":["n1"]`)}},
			{"dangling", "dangling note reference a-missing", []string{person("p1", "I1", `,"note_list":["z-missing"]`), person("p0", "I0", `,"note_list":["a-missing"]`)}},
		}},
		{"vital indexes", checkSyncVitalIndexes, []struct {
			name, failure string
			records       []string
		}{
			{"unset and selected", "", []string{`people {"handle":"p1","gramps_id":"I1","event_ref_list":[{"ref":"e1"}],"birth_ref_index":0,"death_ref_index":-1}`}},
			{"out of range", "invalid Birth reference index on p1", []string{`people {"handle":"p1","gramps_id":"I1","event_ref_list":[{"ref":"e1"}],"birth_ref_index":1}`}},
			{"below unset", "invalid Death reference index on p1", []string{`people {"handle":"p1","gramps_id":"I1","event_ref_list":[],"death_ref_index":-2}`}},
		}},
		{"person memberships", checkSyncPersonMemberships, []struct {
			name, failure string
			records       []string
		}{
			{"reciprocal", "", []string{person("p1", "I1", `,"family_list":["f1"]`), person("p2", "I2", `,"parent_family_list":["f1"]`), family("f1", "F1", `,"father_handle":"p1","child_ref_list":[{"ref":"p2"}]`)}},
			{"missing family", "dangling family reference f9", []string{person("p1", "I1", `,"family_list":["f9"]`)}},
			{"invalid handle", "parent_family_list[0] must be a nonempty handle", []string{person("p1", "I1", `,"parent_family_list":[""]`)}},
			{"lost parent", "reciprocal parent membership in f1", []string{person("p1", "I1", `,"family_list":["f1"]`), family("f1", "F1", "")}},
			{"lost child", "reciprocal child membership in f1", []string{person("p1", "I1", `,"parent_family_list":["f1"]`), family("f1", "F1", "")}},
		}},
		{"family memberships", checkSyncFamilyMemberships, []struct {
			name, failure string
			records       []string
		}{
			{"reciprocal", "", []string{person("p1", "I1", `,"family_list":["f1"]`), person("p2", "I2", `,"parent_family_list":["f1"]`), family("f1", "F1", `,"mother_handle":"p1","child_ref_list":[{"ref":"p2"}]`)}},
			{"missing member", "dangling person reference p1", []string{family("f1", "F1", `,"child_ref_list":[{"ref":"p2"}],"father_handle":"p1"`)}},
			{"lost parent", "person p1's Families to list family f1", []string{person("p1", "I1", ""), person("p2", "I2", ""), family("f1", "F1", `,"father_handle":"p2","mother_handle":"p1"`)}},
			{"lost child", "person p2's Parent families to list family f1", []string{person("p2", "I2", ""), family("f1", "F1", `,"child_ref_list":[{"ref":"p2"}]`)}},
		}},
	} {
		for _, tc := range rule.cases {
			t.Run(rule.name+"/"+tc.name, func(t *testing.T) {
				records := syncRecords(t, tc.records...)
				// Repeated runs over fresh maps must report the same violation.
				for range 5 {
					err := rule.check(records, slices.Sorted(maps.Keys(records)))
					if tc.failure == "" && err != nil || tc.failure != "" && (err == nil || !strings.Contains(err.Error(), tc.failure)) {
						t.Fatalf("got %v, want %q", err, tc.failure)
					}
				}
			})
		}
	}
}

func TestNativeSyncValidationRunsRulesInOrder(t *testing.T) {
	// The dangling family would also fail membership checks; the reference
	// rule runs first, and the missing ID before both.
	records := syncRecords(t, `people {"handle":"p1","gramps_id":"I1","family_list":["f9"],"parent_family_list":[],"event_ref_list":[]}`)
	if err := validateNativeSyncReferences(records); err == nil || !strings.Contains(err.Error(), "dangling family reference f9") {
		t.Fatal("reference rule did not run before memberships", err)
	}
	records["notes/n1"] = resource.RecordSnapshot{Type: resource.Notes, Record: resource.Object{"handle": "n1"}}
	if err := validateNativeSyncReferences(records); err == nil || !strings.Contains(err.Error(), "Gramps ID on notes/n1") {
		t.Fatal("Gramps ID rule did not run first", err)
	}
}
