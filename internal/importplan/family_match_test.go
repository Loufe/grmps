package importplan

import (
	"reflect"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

func TestFamilyAgreementSuggestsAnySharedResolvedEndpoint(t *testing.T) {
	for _, entry := range []struct {
		name      string
		endpoints familyEndpoints
		family    string
		reasons   []string
	}{
		{"father with created mother", familyEndpoints{father: "father"}, `{"father_handle":"father","mother_handle":"mother","child_ref_list":[]}`, []string{"resolved father agrees"}},
		{"mother with absent native father", familyEndpoints{father: "father", mother: "mother"}, `{"father_handle":null,"mother_handle":"mother","child_ref_list":[]}`, []string{"resolved mother agrees"}},
		{"shared child with unknown source parents", familyEndpoints{children: map[string]bool{"child": true}}, `{"father_handle":"father","mother_handle":"mother","child_ref_list":[{"ref":"child"},{"ref":"sibling"}]}`, []string{"1 resolved child endpoints agree"}},
		{"conflicting resolved mother", familyEndpoints{father: "father", mother: "mother", children: map[string]bool{"child": true}}, `{"father_handle":"father","mother_handle":"other","child_ref_list":[{"ref":"child"}]}`, nil},
		{"resolved parent as native child", familyEndpoints{father: "father"}, `{"father_handle":"","mother_handle":"","child_ref_list":[{"ref":"father"}]}`, nil},
	} {
		t.Run(entry.name, func(t *testing.T) {
			var family resource.Object
			if err := jsoninput.Decode([]byte(entry.family), &family); err != nil {
				t.Fatal(err)
			}
			reasons, err := familyAgreement(family, entry.endpoints)
			if err != nil || !reflect.DeepEqual(reasons, entry.reasons) {
				t.Fatal("unexpected family agreement", reasons, err)
			}
		})
	}
}
