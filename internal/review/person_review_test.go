package review

import (
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func TestPersonReviewRetainsNativeReferenceOrderRolesAndDistinctEvidence(t *testing.T) {
	fake := grampsfake.New(t)
	fake.SeedJSON(t, "people", `{"handle":"p","gramps_id":"I1","primary_name":{"first_name":"Example"},"birth_ref_index":1,"death_ref_index":-1,"event_ref_list":[{"ref":"b","role":"Witness","citation_list":["c2"]},{"ref":"a","role":"Primary","citation_list":["c1","c2","c2"]},{"ref":"a","role":"Witness","citation_list":["c3"]}]}`)
	fake.SeedJSON(t, "events", `{"handle":"a","gramps_id":"E1","type":"Birth","citation_list":["c1"]}`)
	fake.SeedJSON(t, "events", `{"handle":"b","gramps_id":"E2","type":"Census","citation_list":[]}`)
	for _, record := range []string{
		`{"handle":"c1","gramps_id":"C1","page":"first claim"}`,
		`{"handle":"c2","gramps_id":"C2","page":"second claim"}`,
		`{"handle":"c3","gramps_id":"C3","page":"third claim"}`,
	} {
		fake.SeedJSON(t, "citations", record)
	}
	lookup := resource.NewLookup(fake.Client())
	person, err := lookup.Find(t.Context(), resource.People, "I1")
	if err != nil {
		t.Fatal(err)
	}
	if err := warmPersonReviews(t.Context(), lookup, []resource.Object{person}); err != nil {
		t.Fatal(err)
	}
	review, err := personReview(t.Context(), lookup, person, false)
	if err != nil {
		t.Fatal(err)
	}
	view, err := resource.ObjectOf(review)
	if err != nil {
		t.Fatal(err)
	}
	events := resource.List(view["events"])
	if len(events) != 3 {
		t.Fatal("references were reordered or collapsed", view)
	}
	for i, want := range []struct{ handle, role, selected, count, referenceCount string }{
		{"b", "Witness", "", "1", "1"},
		{"a", "Primary", "birth", "2", "2"},
		{"a", "Witness", "", "2", "1"},
	} {
		event := events[i]
		if event.Str("handle") != want.handle || event.Str("role") != want.role || event.Str("primary") != want.selected || event.Str("citation_count") != want.count || event.Str("reference_citations") != want.referenceCount {
			t.Fatal("native order, selected vital, role or distinct evidence count changed", i, event, want)
		}
	}
	for _, request := range fake.Requests() {
		if request.Method != "GET" {
			t.Fatal("digest wrote a record", request)
		}
	}
}
