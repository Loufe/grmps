package importplan

import (
	"testing"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/dates"
)

func TestPreparedNameRetainsGEDCOMType(t *testing.T) {
	s := &collection.Snapshot{
		Records: []collection.Record{
			{Ref: "person:1", Kind: "person", Person: &collection.Person{Gender: "unknown"}},
			{Ref: "name:1", Kind: "name", Raw: collection.Row{}, Name: &collection.Name{Given: "Alex", Surname: "Example", Type: "Married Name", Primary: true}},
		},
		Links: []collection.Link{{From: "person:1", To: "name:1", Kind: "name"}},
	}
	if err := s.Index(); err != nil {
		t.Fatal(err)
	}
	p := planner{s: s, aliases: map[string]string{"person:1": "$person"}, namePaths: map[string]string{}}
	_, names, err := p.person(t.Context(), s.Records[0], &Match{Action: "create"})
	if err != nil || len(names) != 1 || names[0].Input.Str("type") != "Married Name" {
		t.Fatal("name type lost in import preparation", names, err)
	}
}

func TestPreparedCitationRetainsGEDCOMDate(t *testing.T) {
	date := collection.DecodeGEDCOMDate("ABT 1900")
	citation := collection.Record{Ref: "citation:1", Kind: "citation", Citation: &collection.Citation{}, Date: &date, Fields: []collection.Field{{Name: "Page", Value: "42"}}}
	s := &collection.Snapshot{
		Records: []collection.Record{citation, {Ref: "source:1", Kind: "source"}},
		Links:   []collection.Link{{From: "citation:1", To: "source:1", Kind: "source"}},
	}
	if err := s.Index(); err != nil {
		t.Fatal(err)
	}
	p := planner{s: s, aliases: map[string]string{"source:1": "$source"}}
	input, err := p.citation(citation)
	if err != nil || dates.DateText(input.Obj("date")) != "about 1900" || input.Str("page") != "42" || input.Str("source_handle") != "$source" {
		t.Fatal("citation date or its evidence binding lost in import preparation", input, err)
	}
	if len(p.issues) != 0 {
		t.Fatal("supported citation date required an omission review", p.issues)
	}
}
