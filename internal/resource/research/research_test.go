package research_test

import (
	"context"
	"reflect"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/research"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func TestResearchSectionsAreSpecificAndOwned(t *testing.T) {
	people := resource.People
	want := []string{"names", "external-ids", "events", "families", "evidence", "notes"}
	sections := research.Sections(people)
	if !reflect.DeepEqual(sections, want) {
		t.Fatal("person sections do not describe its research view", sections)
	}
	sections[0] = "changed"
	if !reflect.DeepEqual(research.Sections(people), want) || len(research.Sections(resource.Tags)) != 0 {
		t.Fatal("catalog leaked ownership or advertised unsupported sections")
	}
	for _, kind := range resource.Types {
		for _, section := range research.Sections(kind) {
			if err := research.Validate(kind, research.Options{Sections: []string{section}}); err != nil {
				t.Fatal("advertised section fails validation", kind.Name, section, err)
			}
		}
	}
	for _, section := range []string{"media", "participants", "hierarchy", "attributes", "provenance", "references", "unknown"} {
		if err := research.Validate(people, research.Options{Sections: []string{section}}); err == nil {
			t.Error("person view accepted unsupported section", section)
		}
	}
}

func TestPersonDetailsRejectsUnsupportedSectionBeforeReads(t *testing.T) {
	fake := grampsfake.New(t)
	lookup, err := research.NewReader(resource.NewLookup(fake.Client()), research.Options{Sections: []string{"media"}})
	if err != nil {
		t.Fatal(err)
	}
	person := resource.Object{"handle": "p", "family_list": []any{"unread-family"}}
	if _, err := research.PersonDetails(context.Background(), lookup, person); err == nil || len(fake.Requests()) != 0 {
		t.Fatal("unsupported section caused linked reads", err, fake.Requests())
	}
}
