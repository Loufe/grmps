package resource_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestFamilyMembershipDiscoveryBatchesAllRolesAndReadsSharedFamiliesOnce(t *testing.T) {
	fake := grampsfake.New(t)
	people := []string{}
	for i := range 130 {
		person := fmt.Sprintf("person-%03d", i)
		people = append(people, person)
		family := resource.Object{"handle": fmt.Sprintf("family-%03d", i), "future": true, "child_ref_list": []any{}}
		switch i % 3 {
		case 0:
			family["father_handle"] = person
		case 1:
			family["mother_handle"] = person
		case 2:
			family["child_ref_list"] = []any{resource.Object{"ref": person, "private": true, "future": "keep"}}
		}
		fake.Seed(t, "families", family)
	}
	fake.SeedJSON(t, "families", `{"handle":"shared","father_handle":"person-000","mother_handle":"person-064","child_ref_list":[{"ref":"person-129","future":9007199254740993}]}`)
	fake.SeedJSON(t, "families", `{"handle":"unrelated","father_handle":"other","child_ref_list":[{"ref":"other-child"}]}`)
	people = append(people, people[0])
	records, err := resource.FamiliesForPeople(t.Context(), fake.Client(), people)
	if err != nil || len(records) != 131 || len(fake.Requests()) != 6 {
		t.Fatal("membership discovery scanned, duplicated or omitted families", len(records), len(fake.Requests()), err)
	}
	for i, record := range records[:130] {
		if record.Str("handle") != fmt.Sprintf("family-%03d", i) || record["future"] != true {
			t.Fatal("membership discovery changed full snapshots or order", record)
		}
	}
	if resource.List(records[130]["child_ref_list"])[0].Str("future") != "9007199254740993" {
		t.Fatal("shared family lost reference metadata", records[130])
	}
	for _, request := range fake.Requests() {
		if request.Method == "POST" {
			query, err := resource.DecodeQuery(request.Body)
			if err != nil || query.Count || len(query.Select) != 1 {
				t.Fatal("membership discovery requested counts or snapshots", query, err)
			}
			for _, clause := range resource.List(query.Where[0]["or"]) {
				if exists := clause.Obj("exists"); exists != nil {
					clause = resource.List(exists["where"])[0]
				}
				if len(clause["value"].([]any)) > 64 {
					t.Fatal("membership discovery exceeded its bound", clause)
				}
			}
		} else if !request.Query.Has("handles") || request.Query.Get("keys") != "" {
			t.Fatal("membership discovery read unrelated or projected families", request)
		}
	}
}

func TestFamilyMembershipDiscoveryExhaustsCursorPagesAndValidatesInput(t *testing.T) {
	fake := grampsfake.New(t)
	for i := range 1001 {
		fake.Seed(t, "families", resource.Object{"handle": fmt.Sprintf("family-%04d", i), "child_ref_list": []any{resource.Object{"ref": "child"}}})
	}
	records, err := resource.FamiliesForPeople(t.Context(), fake.Client(), []string{"child"})
	if err != nil || len(records) != 1001 || len(fake.Requests()) != 18 {
		t.Fatal("family memberships were truncated", len(records), len(fake.Requests()), err)
	}
	start := len(fake.Requests())
	if empty, err := resource.FamiliesForPeople(t.Context(), fake.Client(), nil); err != nil || len(empty) != 0 || len(fake.Requests()) != start {
		t.Fatal("empty selection read families", empty, err)
	}
	for _, handle := range []string{"", "bad/path", "bad,handle"} {
		if _, err := resource.FamiliesForPeople(t.Context(), fake.Client(), []string{handle}); err == nil || len(fake.Requests()) != start {
			t.Fatal("invalid member handle reached the server", handle, err)
		}
	}
}

func TestFamilyMembershipDiscoveryRejectsUntrustedIdentitiesAndFreshMemberships(t *testing.T) {
	for _, test := range []struct{ rows, family string }{
		{`[{}]`, `{"handle":"h","father_handle":"person"}`},
		{`[{"handle":"bad/path"}]`, `{"handle":"h","father_handle":"person"}`},
		{`[{"handle":"h"},{"handle":"h"}]`, `{"handle":"h","father_handle":"person"}`},
		{`[{"handle":"missing"}]`, `{"handle":"h","father_handle":"person"}`},
		{`[{"handle":"h"}]`, `{"handle":"h","father_handle":"changed"}`},
		{`[{"handle":"h"}]`, `{"handle":"h","father_handle":"person","child_ref_list":[42]}`},
	} {
		fake := grampsfake.New(t)
		fake.SeedJSON(t, "families", test.family)
		fake.Override("POST /api/families/query/", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
			testcheck.Check(t).Result(fmt.Fprintf(w, `{"items":%s,"next_after":null}`, test.rows))
		})
		client := fake.Client()
		records, err := resource.FamiliesForPeople(t.Context(), client, []string{"person"})
		if err == nil || records != nil {
			t.Fatal("unsafe family membership returned partial output", test, records, err)
		}
	}
}
