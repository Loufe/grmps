package resource

import (
	"slices"
	"testing"
)

func TestRepeatedFamilyEventLinksRequirePlainReferencesAndBuiltInRoles(t *testing.T) {
	for _, test := range []struct {
		refs string
		want []string
	}{
		{`[{"ref":"e","role":"Primary"},{"ref":"e","role":"Family","citation_list":[],"private":false}]`, []string{"e"}},
		{`[{"ref":"e","role":"Primary","private":true},{"ref":"e","role":"Family"}]`, nil},
		{`[{"ref":"e","role":"Primary","new_field":null},{"ref":"e","role":"Family"}]`, nil},
		{`[{"ref":"e","role":"Primary","note_list":["n"]},{"ref":"e","role":"Family"}]`, nil},
		{`[{"ref":"e","role":"Primary"},{"ref":"e","role":"Family"},{"ref":"e","role":"Witness"}]`, nil},
		{`[{"ref":"e","role":"Primary"},{"ref":"e","role":"Family"},{"ref":"a","role":"Family"},{"ref":"a","role":"Primary"}]`, []string{"a", "e"}},
		{`[{"ref":"e","role":"Primary"},{"ref":"e","role":{"_class":"EventRoleType","value":0,"string":"Family"}}]`, nil},
		{`[{"ref":"e","role":"Primary"},{"ref":"e","role":"Family"},null]`, nil},
	} {
		record, err := DecodeMutationInput([]byte(`{"event_ref_list":` + test.refs + `}`))
		if err != nil {
			t.Fatal(err)
		}
		if got := RepeatedFamilyEventLinks(record); !slices.Equal(got, test.want) {
			t.Errorf("%s matched %v, want %v", test.refs, got, test.want)
		}
	}
}
