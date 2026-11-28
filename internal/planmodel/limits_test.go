package planmodel

import (
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func TestFamilyRecordChangesCountPeopleOncePerNativeWrite(t *testing.T) {
	for _, test := range []struct {
		name          string
		before, after resource.Object
		want          int
	}{
		{
			"parent swap",
			resource.Object{"father_handle": "first", "mother_handle": "second"},
			resource.Object{"father_handle": "second", "mother_handle": "first"},
			3,
		},
		{
			"several relationships with one child",
			nil,
			resource.Object{"child_ref_list": []any{map[string]any{"ref": "child", "frel": "Birth"}, map[string]any{"ref": "child", "frel": "Adopted"}}},
			2,
		},
		{
			"relationship metadata only",
			resource.Object{"child_ref_list": []any{map[string]any{"ref": "child", "frel": "Birth"}}},
			resource.Object{"child_ref_list": []any{map[string]any{"ref": "child", "frel": "Adopted"}}},
			1,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := FamilyRecordChanges(test.before, test.after); got != test.want {
				t.Fatalf("native changes = %d, want %d", got, test.want)
			}
		})
	}
}
