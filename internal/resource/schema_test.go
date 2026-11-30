package resource

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource/schema"
)

func TestPinnedRecordSchemasAndNestedReferences(t *testing.T) {
	for _, kind := range Types {
		s, err := schema.Record(kind.Kind())
		if err != nil || s.Type != "object" || s.Properties["handle"] == nil {
			t.Fatalf("missing %s record schema: %v, %v", kind.Name, s, err)
		}
	}
	for _, test := range []struct {
		kind Type
		json string
	}{
		{People, `{"primary_name":{"first_name":"Maria","surname_list":[{"surname":"Sample","primary":true}]},"gender":3}`},
		{Events, `{"date":{"text":"about 1880","dateval":[0,0,1880,false]},"type":"Birth"}`},
		{Sources, `{"reporef_list":[{"ref":"r1","media_type":"Book","call_number":"123"}]}`},
		{Sources, `{"attribute_list":[{"_class":"SrcAttribute","private":true,"type":"Status","value":"Open"}]}`},
		{Notes, `{"_class":"Note","text":{"_class":"StyledText","string":"\t text\n","tags":[]},"format":1}`},
		{Notes, `{"text":{"tags":[{"name":"Bold","value":null,"ranges":[[0,1]]}]}}`},
		{Repositories, `{"urls":[{"path":"https://example.org","type":"Web Home","private":false}]}`},
		{Families, `{"event_ref_list":[{"_class":"EventRef","ref":"e1","role":"Family","private":false,"citation_list":["c1"],"note_list":[],"attribute_list":[]}]}`},
		{People, `{"event_ref_list":[{"ref":"e1","role":"Witness","citation_list":[]}]}`},
		{Events, `{"date":{"dateval":[0,0,1880,false],"year":1880}}`},
		{Events, `{"media_list":[{"ref":"o1","rect":[]},{"ref":"o2","rect":null}]}`},
		{People, `{"lds_ord_list":[{"famc":""}]}`},
		// The server rejects unknown keys, wrong types and nulls with a 400.
		{Sources, `{"new_unknown_field":"value","title":null}`},
		{People, `{"gender":4,"primary_name":{"first_name":42}}`},
	} {
		var patch Object
		if err := jsoninput.Decode([]byte(test.json), &patch); err != nil {
			t.Fatal(err)
		}
		if err := validatePatch(test.kind, patch); err != nil {
			t.Fatalf("valid %s patch rejected: %v", test.kind, err)
		}
	}
}

func TestProtectedAndDroppedFieldsAreRejected(t *testing.T) {
	for _, test := range []struct {
		kind        Type
		json, field string
	}{
		{People, `{"handle":"new"}`, "handle"},
		{People, `{"gramps_id":"I1"}`, "gramps_id"},
		{People, `{"profile":{}}`, "profile"},
		{People, `{"family_list":[]}`, "family_list"},
		{People, `{"birth_ref_index":0}`, "birth_ref_index"},
		{Families, `{"child_ref_list":[]}`, "child_ref_list"},
		{Families, `{"father_handle":"p1"}`, "father_handle"},
		{Families, `{"complete":1}`, "complete"},
		{People, `{"primary_name":{"complete":true}}`, "primary_name.complete"},
		{People, `{"gender":1.0}`, "gender"},
		{Citations, `{"confidence":2e0}`, "confidence"},
		{Media, `{"checksum":"fake"}`, "checksum"},
		{Media, `{"path":"new.jpg"}`, "path"},
		{Notes, `{"format":2}`, "format"},
		{Events, `{"date":{"year":1900}}`, "date.year"},
		{Events, `{"date":{"dateval":[0,0,1880,false],"year":1881}}`, "date.year"},
		{Events, `{"date":{"dateval":[0,0,1880]}}`, "date"},
		{Repositories, `{"profile":{}}`, "profile"},
		{Events, `{"type":{"value":1,"string":""}}`, "type"},
		{People, `{"event_ref_list":[{"ref":"e1","role":{"_class":"EventRoleType","value":1,"string":""}}]}`, "event_ref_list[0].role"},
		{Events, `{"media_list":[{"ref":"o1","rect":false}]}`, "media_list[0].rect"},
		{Events, `{"media_list":[{"ref":"o1","rect":""}]}`, "media_list[0].rect"},
		{People, `{"lds_ord_list":[{"famc":0}]}`, "lds_ord_list[0].famc"},
	} {
		t.Run(test.kind.Name+"/"+test.json, func(t *testing.T) {
			var patch Object
			if err := jsoninput.Decode([]byte(test.json), &patch); err != nil {
				t.Fatal(err)
			}
			if err := validatePatch(test.kind, patch); err == nil || !strings.Contains(err.Error(), test.field) {
				t.Fatalf("invalid patch accepted or field not identified: %v", err)
			}
		})
	}
}

func TestValidateNativeStateReportsTheFirstSortedProblem(t *testing.T) {
	state := Object{"_class": "Note", "handle": "note1", "gramps_id": json.Number("5"), "private": "no", "text": "plain", "type": json.Number("1")}
	for range 50 {
		err := ValidateNativeState(Notes, state)
		if err == nil || !strings.Contains(err.Error(), ".gramps_id ") {
			t.Fatal("native state problem depends on map order:", err)
		}
	}
}

func TestResolvedSchemasAreCachedPerTypeWithoutSharingAdjustments(t *testing.T) {
	people, err := schema.Record(People.Kind())
	if err != nil {
		t.Fatal(err)
	}
	if again, err := schema.Record(People.Kind()); err != nil || again != people {
		t.Fatal("record schema was resolved again", err)
	}
	attribute, err := schema.Resolve(people.Properties["attribute_list"])
	if err != nil {
		t.Fatal(err)
	}
	if again, err := schema.Resolve(people.Properties["attribute_list"]); err != nil || again != attribute {
		t.Fatal("schema node was resolved again", err)
	}
	personItem, _ := schema.Resolve(attribute.Items)
	for _, kind := range []Type{Sources, Citations} {
		root, err := schema.Record(kind.Kind())
		if err != nil {
			t.Fatal(err)
		}
		list, _ := schema.Resolve(root.Properties["attribute_list"])
		item, _ := schema.Resolve(list.Items)
		if item == personItem || item.Properties["type"] == nil {
			t.Fatal(kind.Name, "attributes share the ordinary attribute schema")
		}
	}
	if again, _ := schema.Resolve(attribute.Items); again != personItem {
		t.Fatal("source attribute adjustment changed the shared attribute schema")
	}
}

// validatePatch validates a caller's patch as mutations do: normalized by
// Clone, then checked against the pinned record schema.
func validatePatch(kind Type, patch Object) error {
	owned, err := Clone(patch)
	if err != nil {
		return err
	}
	return schema.ValidatePatch(kind.Kind(), owned)
}
