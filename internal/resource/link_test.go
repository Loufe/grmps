package resource

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestResolvedEvidenceSelectorsMatchNativeLinks(t *testing.T) {
	for _, test := range []struct{ name, evidence string }{
		{"empty", `"citation_list":[],"note_list":[]`},
		{"nonempty", `"citation_list":["C1"],"note_list":["N1"]`},
	} {
		t.Run(test.name, func(t *testing.T) {
			evidence := test.evidence
			lookup := NewLookup(nil)
			for kind, record := range map[Type]Object{
				People:    {"handle": "p1", "gramps_id": "I1"},
				Citations: {"handle": "c1", "gramps_id": "C1"},
				Notes:     {"handle": "n1", "gramps_id": "N1"},
			} {
				if err := lookup.Remember(kind, record); err != nil {
					t.Fatal(err)
				}
			}
			var record Object
			if err := jsoninput.Decode([]byte(`{"person_ref_list":[{"ref":"p1","rel":"Godparent",`+strings.NewReplacer("C1", "c1", "N1", "n1").Replace(evidence)+`,"future":9007199254740993}]}`), &record); err != nil {
				t.Fatal(err)
			}
			before, _ := Clone(record)
			op, err := ParseLinkOperation(People, "replace", `person_ref_list={"match":{"ref":"I1","rel":"Godparent",`+evidence+`},"value":{"private":true}}`)
			if err != nil {
				t.Fatal(err)
			}
			if err := ApplyLinkOperations(context.Background(), lookup, record, []LinkOperation{op}); err != nil {
				t.Fatalf("resolved evidence selector did not match native arrays: %v", err)
			}
			want, _ := Clone(before)
			List(want["person_ref_list"])[0]["private"] = true
			if !reflect.DeepEqual(record, want) {
				t.Fatalf("selected reference lost its evidence or unknown metadata: %v", record)
			}
			if op.Match.Str("ref") != "I1" {
				t.Fatal("resolution changed the caller's identifier intent", op)
			}
			// Reuse retains the original identifier intent and a no-op result.
			if err := ApplyLinkOperations(context.Background(), lookup, record, []LinkOperation{op}); err != nil || !reflect.DeepEqual(record, want) {
				t.Fatalf("reusing a resolved link changed or rejected it: %v, %v", record, err)
			}
		})
	}
}

func TestLinkSelectorsPreserveDistinctReferenceMetadata(t *testing.T) {
	var before Object
	testcheck.Require(t).Error(jsoninput.Decode([]byte(`{"birth_ref_index":0,"death_ref_index":-1,"event_ref_list":[{"ref":"e1","role":"Primary","primary_future":{"number":9007199254740993}},{"ref":"e1","role":"Witness","note_list":["n1"],"witness_future":"keep"}]}`), &before))
	after, _ := Clone(before)
	op, err := ParseLinkOperation(People, "replace", `event_ref_list={"match":{"ref":"e1","role":"Witness"},"value":{"role":"Informant","private":true}}`)
	if err != nil {
		t.Fatal(err)
	}
	if err := EditLink(after, op); err != nil {
		t.Fatal(err)
	}
	refs := List(after["event_ref_list"])
	if !reflect.DeepEqual(refs[0], List(before["event_ref_list"])[0]) || refs[1].Str("role") != "Informant" || refs[1].Str("witness_future") != "keep" || !reflect.DeepEqual(refs[1]["note_list"], []any{"n1"}) {
		t.Fatalf("selected link lost metadata or changed another role: %v", after)
	}
	if field, err := MissingField(People, before, after); err != nil || field != "" {
		t.Fatalf("reference matched the wrong repeated target at %s: %v", field, err)
	}
	if err := ProtectPrimaryEvents(before, after); err != nil {
		t.Fatalf("secondary event edit changed primary birth: %v", err)
	}
	stable, _ := Clone(after)
	duplicate, _ := ParseLinkOperation(People, "replace", `event_ref_list={"match":{"ref":"e1","role":"Informant"},"value":{"role":"Primary"}}`)
	if err := EditLink(after, duplicate); err == nil || !reflect.DeepEqual(stable, after) {
		t.Fatal("replacement duplicated another role or mutated on failure")
	}
	remove, _ := ParseLinkOperation(People, "remove", `event_ref_list={"ref":"e1"}`)
	if err := EditLink(after, remove); err == nil || !strings.Contains(err.Error(), "multiple links") {
		t.Fatalf("ambiguous selector was allowed: %v", err)
	}
	remove, _ = ParseLinkOperation(People, "remove", `event_ref_list={"ref":"e1","role":"Informant"}`)
	if err := EditLink(after, remove); err != nil || len(List(after["event_ref_list"])) != 1 {
		t.Fatalf("specific selector did not remove one link: %v, %v", after, err)
	}
	if err := EditLink(after, remove); err != nil {
		t.Fatalf("absent removal failed: %v", err)
	}
	if List(before["event_ref_list"])[1].Str("role") != "Witness" {
		t.Fatal("owned link edit changed original snapshot")
	}
}

func TestLinkAdditionIsIdempotentAndDoesNotOverwrite(t *testing.T) {
	record := Object{}
	op, err := ParseLinkOperation(People, "add", `person_ref_list={"ref":"p2","rel":"Godparent","citation_list":["c1"]}`)
	if err != nil {
		t.Fatal(err)
	}
	if err := EditLink(record, op); err != nil {
		t.Fatal(err)
	}
	List(record["person_ref_list"])[0]["future"] = "keep"
	stable, _ := Clone(record)
	if err := EditLink(record, op); err != nil || !reflect.DeepEqual(stable, record) {
		t.Fatalf("repeat addition replaced stored metadata: %v, %v", record, err)
	}
	changed, _ := ParseLinkOperation(People, "add", `person_ref_list={"ref":"p2","rel":"Godparent","citation_list":[]}`)
	if err := EditLink(record, changed); err == nil || !reflect.DeepEqual(stable, record) {
		t.Fatal("addition silently overwrote an existing link")
	}
}

func TestLinkOperationRejectsMalformedAndProtectedInput(t *testing.T) {
	for _, test := range []struct {
		kind          Type
		action, input string
	}{
		{People, "add", `event_ref_list={"ref":"E1"}`},
		{People, "add", `person_ref_list={"ref":"I2"}`},
		{People, "remove", `event_ref_list={"role":"Witness"}`},
		{People, "replace", `event_ref_list={"match":{"ref":"E1","rol":"Witness"},"value":{"role":"Primary"}}`},
		{People, "replace", `event_ref_list={"match":{"ref":"E1"},"value":{},"extra":true}`},
		{People, "replace", `event_ref_list={"match":{"ref":"E1"},"value":{"ref":""}}`},
		{People, "add", `alternate_names.0.event_ref_list={"ref":"E1","role":"Witness"}`},
		{Families, "add", `child_ref_list={"ref":"I2","frel":"Birth","mrel":"Birth"}`},
		{People, "add", `event_ref_list=[]`},
		{People, "remove", `event_ref_list={"ref":"E1","future":"bad"}`},
	} {
		if _, err := ParseLinkOperation(test.kind, test.action, test.input); err == nil {
			t.Errorf("invalid link operation succeeded: %s %s", test.action, test.input)
		}
	}
}

func TestEditLinkWritesNestedListsInPlace(t *testing.T) {
	record := Object{}
	add := LinkOperation{Path: "outer.person_ref_list", Action: "add", Target: People, Match: Object{"ref": "p1"}, Value: Object{"ref": "p1", "rel": "Godparent"}}
	if err := EditLink(record, add); err != nil {
		t.Fatal(err)
	}
	if refs := List(record.Obj("outer")["person_ref_list"]); len(refs) != 1 || refs[0].Str("ref") != "p1" || record["person_ref_list"] != nil {
		t.Fatalf("added link was not stored in its nested list: %v", record)
	}
	remove := LinkOperation{Path: "outer.person_ref_list", Action: "remove", Target: People, Match: Object{"ref": "p1"}}
	if err := EditLink(record, remove); err != nil || len(List(record.Obj("outer")["person_ref_list"])) != 0 || record["person_ref_list"] != nil {
		t.Fatalf("removed link was not taken from its nested list: %v, %v", record, err)
	}
	missing := Object{}
	if err := EditLink(missing, LinkOperation{Path: "outer.person_ref_list", Action: "replace", Match: Object{"ref": "p1"}}); err == nil || len(missing) != 0 {
		t.Fatalf("replacing in a missing nested list was accepted or created ancestors: %v, %v", missing, err)
	}
}
