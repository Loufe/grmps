package research_test

import (
	"reflect"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/research"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func TestFamilyResearchOwnsInputAndDoesNotStripCachedEvidence(t *testing.T) {
	fake := grampsfake.New(t)
	fake.SeedJSON(t, "events", `{"handle":"event","gramps_id":"E1","citation_list":["unread-citation"],"note_list":["unread-note"]}`)
	family, err := resource.DecodeMutationInput([]byte(`{"handle":"family","event_ref_list":[{"ref":"event","role":"Family","future":9007199254740993}],"child_ref_list":[{"ref":"unread-child"}],"future":9007199254740993}`))
	if err != nil {
		t.Fatal(err)
	}
	original, err := resource.Clone(family)
	if err != nil {
		t.Fatal(err)
	}
	lookup, err := research.NewReader(resource.NewLookup(fake.Client()), research.Options{Sections: []string{"events"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := lookup.WarmSelection(t.Context(), resource.Families, []resource.Object{family}); err != nil {
		t.Fatal(err)
	}
	view, err := research.Details(t.Context(), lookup, resource.Families, family)
	if err != nil {
		t.Fatal(err)
	}
	// Mutating a displayed reference must not change caller or cached records.
	view.Events.Records[0].Reference["future"] = "changed"
	cached, err := lookup.ByHandle(t.Context(), resource.Events, "event")
	if err != nil || !reflect.DeepEqual(cached, fake.Record(resource.Events, "event")) || !reflect.DeepEqual(family, original) || len(fake.Requests()) != 1 {
		t.Fatal("family research modified input, stripped cached evidence or read an unselected section", family, cached, err, fake.Requests())
	}
}
