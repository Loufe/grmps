package write

import (
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func TestFamilyEventWarningRequiresVerifiedNativeEffect(t *testing.T) {
	effects, err := TransactionEffects([]byte(`[{"_class":"Family","type":"update","handle":"f",
		"old":{"_class":"Family","handle":"f","event_ref_list":[{"_class":"EventRef","ref":"e","role":{"_class":"EventRoleType","value":8,"string":""}}]},
		"new":{"_class":"Family","handle":"f","event_ref_list":[{"_class":"EventRef","ref":"e","role":{"_class":"EventRoleType","value":8,"string":""}},{"_class":"EventRef","ref":"e","role":{"_class":"EventRoleType","value":1,"string":""}}]}}]`))
	if err != nil {
		t.Fatal(err)
	}
	known, diffs := EffectResults(effects)
	warnings := Warnings(diffs...)
	if len(warnings) != 1 || warnings[0].Code != resource.FamilyEventLinkRepeated || !known.Verified {
		t.Fatal(known, warnings)
	}
	effects[0].Unknown = true
	unknown, diffs := EffectResults(effects)
	if len(Warnings(diffs...)) != 0 || unknown.Verified {
		t.Fatal(unknown)
	}
}
