package importplan

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/resource"
)

func TestPrimaryEventSelection(t *testing.T) {
	type fact struct {
		ref, kind string
		preferred bool
	}
	birth := fact{"event:1", "Birth", false}
	alternate := fact{"event:2", "Birth", false}
	preferred := fact{"event:2", "Birth", true}
	death := fact{"event:3", "Death", false}
	for _, tc := range []struct {
		name     string
		facts    []fact
		existing resource.Object
		explicit map[string]string
		omit     []string
		unset    []string
		want     map[string]string
		issues   []string
		err      string
	}{
		{name: "unflagged birth and death", facts: []fact{birth, death}, want: map[string]string{"birth": birth.ref, "death": death.ref}},
		{name: "unique flagged preference", facts: []fact{birth, preferred}, want: map[string]string{"birth": preferred.ref}},
		{name: "unflagged competing births", facts: []fact{birth, alternate}, issues: []string{"primary_birth:person:1"}},
		{name: "conflicting flagged births", facts: []fact{{"event:1", "Birth", true}, preferred}, issues: []string{"primary_birth:person:1"}},
		{name: "reviewed competing birth", facts: []fact{birth, alternate}, explicit: map[string]string{"birth": alternate.ref}, want: map[string]string{"birth": alternate.ref}},
		{name: "review overrides native preference", facts: []fact{birth, preferred}, explicit: map[string]string{"birth": birth.ref}, want: map[string]string{"birth": birth.ref}},
		{name: "preserve existing birth and fill death", facts: []fact{birth, death}, existing: resource.Object{"birth_ref_index": 0, "death_ref_index": -1}, want: map[string]string{"death": death.ref}},
		{name: "preserve existing competing choice", facts: []fact{birth, alternate}, existing: resource.Object{"birth_ref_index": 0}},
		{name: "review cannot replace existing birth", facts: []fact{birth, preferred}, existing: resource.Object{"birth_ref_index": 1}, explicit: map[string]string{"birth": birth.ref}},
		{name: "fill missing existing birth", facts: []fact{birth}, existing: resource.Object{"birth_ref_index": -1}, want: map[string]string{"birth": birth.ref}},
		{name: "omitted alternative", facts: []fact{birth, preferred}, omit: []string{preferred.ref}, want: map[string]string{"birth": birth.ref}},
		{name: "all births omitted", facts: []fact{birth}, omit: []string{birth.ref}},
		{name: "wrong event type", facts: []fact{birth, death}, explicit: map[string]string{"birth": death.ref}, err: "retained birth event owned by this person"},
		{name: "missing owner", facts: []fact{birth}, explicit: map[string]string{"birth": "event:other"}, err: "retained birth event owned by this person"},
		{name: "omitted review event", facts: []fact{birth}, omit: []string{birth.ref}, explicit: map[string]string{"birth": birth.ref}, err: "retained birth event owned by this person"},
		{name: "unknown selection kind", facts: []fact{birth}, explicit: map[string]string{"baptism": birth.ref}, err: "accepts only birth and death"},
		{name: "empty review event", facts: []fact{birth}, explicit: map[string]string{"birth": ""}, err: "retained birth event owned by this person"},
		{name: "acknowledged unset birth", facts: []fact{birth, death}, unset: []string{"birth"}, want: map[string]string{"death": death.ref}},
		{name: "review leaves acknowledged unset birth", facts: []fact{birth}, explicit: map[string]string{"birth": birth.ref}, unset: []string{"birth"}},
		{name: "validate review before acknowledged unset", facts: []fact{birth}, explicit: map[string]string{"birth": "event:missing"}, unset: []string{"birth"}, err: "retained birth event owned by this person"},
		{name: "validate review before existing choice", facts: []fact{birth}, explicit: map[string]string{"birth": "event:missing"}, existing: resource.Object{"birth_ref_index": 0}, err: "retained birth event owned by this person"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &collection.Snapshot{Records: []collection.Record{{Ref: "person:1", Kind: "person", Person: &collection.Person{Gender: "unknown"}}}}
			m := &Match{Source: "person:1", Kind: "person", Action: "create", PrimaryEvents: tc.explicit}
			if tc.existing != nil {
				m.Action = "existing"
				var err error
				m.Snapshot, err = resource.Clone(tc.existing)
				if err != nil {
					t.Fatal(err)
				}
			}
			p := planner{s: s, matches: map[string]*Match{m.Source: m}, aliases: map[string]string{m.Source: "$person"}, retainedUnset: map[string]map[string]bool{m.Source: {}}}
			for _, kind := range tc.unset {
				p.retainedUnset[m.Source][kind] = true
			}
			for _, f := range tc.facts {
				s.Records = append(s.Records, collection.Record{Ref: f.ref, Kind: "event", Label: f.kind, Event: &collection.Event{}})
				s.Links = append(s.Links, collection.Link{From: m.Source, To: f.ref, Kind: "event", Event: &collection.EventLink{Role: "Primary", Preferred: f.preferred}})
				if !slices.Contains(tc.omit, f.ref) {
					p.aliases[f.ref] = "$" + OperationKey(f.ref)
				}
			}
			if err := s.Index(); err != nil {
				t.Fatal(err)
			}
			err := p.selectPrimaryEvents()
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("expected %q, got %v", tc.err, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			want := tc.want
			if want == nil {
				want = map[string]string{}
			}
			if !reflect.DeepEqual(p.primaryEvents[m.Source], want) {
				t.Fatalf("primary choices %v, expected %v", p.primaryEvents[m.Source], want)
			}
			keys := []string{}
			for _, issue := range p.issues {
				keys = append(keys, issue.Key())
			}
			if !slices.Equal(keys, tc.issues) {
				t.Fatalf("review issues %v, expected %v", keys, tc.issues)
			}
		})
	}
}

func TestPrimaryEventReviewRejectsWrongMappingSubject(t *testing.T) {
	for _, m := range []Match{
		{Source: "person:1", Kind: "person", Action: "omit"},
		{Source: "person:1", Kind: "person", Action: "existing", Boundary: true},
		{Source: "event:1", Kind: "event", Action: "create"},
	} {
		m.PrimaryEvents = map[string]string{"birth": "event:1"}
		s := &collection.Snapshot{Records: []collection.Record{{Ref: m.Source, Kind: string(m.Kind)}}}
		p := planner{s: s, matches: map[string]*Match{m.Source: &m}}
		if err := p.selectPrimaryEvents(); err == nil || !strings.Contains(err.Error(), "selected, retained person") {
			t.Fatalf("invalid review accepted: %+v, %v", m, err)
		}
	}
}

func TestPrimaryEventCandidatesRetainOnlyOwnedPrimaryRolesInSourceOrder(t *testing.T) {
	s := &collection.Snapshot{
		Records: []collection.Record{
			{Ref: "person:1", Kind: "person", Person: &collection.Person{Gender: "unknown"}},
			{Ref: "event:2", Kind: "event", Label: "Birth", Event: &collection.Event{}},
			{Ref: "event:1", Kind: "event", Label: "Birth", Event: &collection.Event{}},
			{Ref: "event:witness", Kind: "event", Label: "Birth", Event: &collection.Event{}},
			{Ref: "event:omitted", Kind: "event", Label: "Birth", Event: &collection.Event{}},
			{Ref: "event:death", Kind: "event", Label: "Death", Event: &collection.Event{}},
		},
		Links: []collection.Link{
			{From: "person:1", To: "event:2", Kind: "event", Event: &collection.EventLink{Role: "Primary", Preferred: true}},
			{From: "person:1", To: "event:1", Kind: "event"},
			{From: "person:1", To: "event:2", Kind: "event"},
			{From: "person:1", To: "event:witness", Kind: "event", Event: &collection.EventLink{Role: "Witness"}},
			{From: "person:1", To: "event:omitted", Kind: "event"},
			{From: "person:1", To: "event:death", Kind: "event"},
			{From: "person:1", To: "event:missing", Kind: "event"},
		},
	}
	if err := s.Index(); err != nil {
		t.Fatal(err)
	}
	p := planner{s: s, aliases: map[string]string{}}
	for _, ref := range []string{"event:2", "event:1", "event:witness", "event:death", "event:missing"} {
		p.aliases[ref] = "$" + OperationKey(ref)
	}
	candidates, preferred := p.primaryEventCandidates("person:1", "birth")
	if !slices.Equal(candidates, []string{"event:2", "event:1"}) || !slices.Equal(preferred, []string{"event:2"}) {
		t.Fatal("primary candidates changed roles, retention, order or preference", candidates, preferred)
	}
}
