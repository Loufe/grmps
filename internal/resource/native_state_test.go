package resource

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource/schema"
)

func TestValidateNativeStatePreservesProtocolValues(t *testing.T) {
	for _, test := range []struct {
		name   string
		kind   Type
		native string
	}{
		{"unknown fields", Notes, `{"_class":"Note","future":{"_object":true,"number":9007199254740993}}`},
		{"native enum", Events, `{"_class":"Event","type":{"_class":"EventType","value":9007199254740993,"string":"Custom","_object":true}}`},
		{"source attribute", Sources, `{"_class":"Source","attribute_list":[{"_class":"SrcAttribute","value":"Open"}]}`},
		{"nullable parents", Families, `{"_class":"Family","father_handle":null,"mother_handle":null}`},
		{"nullable rectangle", Events, `{"_class":"Event","media_list":[{"_class":"MediaRef","rect":null}]}`},
		{"nullable ordinance family", People, `{"_class":"Person","lds_ord_list":[{"_class":"LdsOrd","famc":null}]}`},
		{"untyped tag value", Notes, `{"_class":"Note","text":{"_class":"StyledText","tags":[{"_class":"StyledTextTag","value":null}]}}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			var state Object
			if err := jsoninput.Decode([]byte(test.native), &state); err != nil {
				t.Fatal(err)
			}
			before, err := Clone(state)
			if err != nil {
				t.Fatal(err)
			}
			if err := ValidateNativeState(test.kind, state); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(state, before) {
				t.Fatalf("validation changed native state: %v, want %v", state, before)
			}
		})
	}
}

func TestValidateNativeStateRejectsMalformedObjects(t *testing.T) {
	for _, test := range []struct {
		name         string
		kind         Type
		native, want string
	}{
		{"reserved field precedes class", Notes, `{"_object":false,"_class":"Other"}`, "native state  must not include _object"},
		{"missing class", Notes, `{}`, "native state  requires _class Note"},
		{"wrong class", Notes, `{"_class":"Other"}`, "native state  requires _class Note"},
		{"nested class", People, `{"_class":"Person","primary_name":{"first_name":"Casey"}}`, "native state .primary_name requires _class Name"},
		{"nested object", People, `{"_class":"Person","primary_name":"Casey"}`, "native state .primary_name must be object"},
		{"nested field order", People, `{"_class":"Person","primary_name":{"_class":"Name","first_name":1,"surname_list":false}}`, "native state .primary_name.first_name must be string"},
		{"array item", Events, `{"_class":"Event","media_list":[{"_class":"MediaRef","ref":1}]}`, "native state .media_list[0].ref must be string"},
		{"source attribute class", Sources, `{"_class":"Source","attribute_list":[{"_class":"Attribute"}]}`, "native state .attribute_list[0] requires _class SrcAttribute"},
		{"nonnullable field", Notes, `{"_class":"Note","handle":null}`, "native state .handle cannot be null"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var state Object
			if err := jsoninput.Decode([]byte(test.native), &state); err != nil {
				t.Fatal(err)
			}
			if err := ValidateNativeState(test.kind, state); err == nil || err.Error() != test.want {
				t.Fatalf("ValidateNativeState(%s) = %v, want %q", test.native, err, test.want)
			}
		})
	}
}

func TestValidateNativeStateNativeEnumValues(t *testing.T) {
	for _, test := range []struct {
		name, native, want string
	}{
		{"missing value", `{"_class":"EventType","string":""}`, "native enum .type requires an exact value"},
		{"string value", `{"_class":"EventType","value":"1","string":""}`, "native enum .type requires an exact value"},
		{"decimal value", `{"_class":"EventType","value":1.0,"string":""}`, "native enum .type requires an integer value"},
		{"overflow value", `{"_class":"EventType","value":9223372036854775808,"string":""}`, "native enum .type requires an integer value"},
		{"missing string", `{"_class":"EventType","value":1}`, "native enum .type requires its custom string"},
		{"number string", `{"_class":"EventType","value":1,"string":2}`, "native enum .type requires its custom string"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var value map[string]any
			if err := jsoninput.Decode([]byte(test.native), &value); err != nil {
				t.Fatal(err)
			}
			state := Object{"_class": "Event", "type": value}
			if err := ValidateNativeState(Events, state); err == nil || err.Error() != test.want {
				t.Fatalf("ValidateNativeState(%v) = %v, want %q", state, err, test.want)
			}
		})
	}
}

func TestValidateNativeStateExactNumbers(t *testing.T) {
	for _, test := range []struct {
		name, typ string
		value     any
		valid     bool
	}{
		{"large integer", "integer", json.Number("9007199254740993"), true},
		{"decimal integer", "integer", json.Number("1.0"), false},
		{"exponent integer", "integer", json.Number("1e0"), false},
		{"overflow integer", "integer", json.Number("9223372036854775808"), false},
		{"Go integer", "integer", 1, false},
		{"Go float", "number", float64(1), false},
		{"decimal number", "number", json.Number("1.5"), true},
		{"exponent number", "number", json.Number("1e100"), true},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := validateNativeState(People, &schema.Node{Type: test.typ}, test.value, ".value")
			if (err == nil) != test.valid {
				t.Fatalf("validateNativeState(%s, %v) = %v, want valid=%v", test.typ, test.value, err, test.valid)
			}
		})
	}
}
