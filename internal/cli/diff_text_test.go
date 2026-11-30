package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

func TestDiffOutputPreservesCompleteChangedValues(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name, format string
		save         bool
	}{
		{"json", "json", false},
		{"text", "text", false},
		{"saved text", "text", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			fake, base := recordServer(t)
			prefix := strings.Repeat("Shared opening. ", 10)
			fake.Seed(t, "sources", resource.Object{"handle": "s1", "gramps_id": "S1", "title": prefix + "Before", "future": resource.Object{"changed": "present"}})
			args := append(slices.Clone(base), "sources", "edit", "S1", "--title", prefix+"After", "--input", `{"future":{"added":null,"changed":null,"items":[{"ref":"keep","future_code":9007199254740993}]}}`, "--result", "diff", "--format", test.format)
			path := filepath.Join(t.TempDir(), "diff.json")
			if test.save {
				args = append(args, "--save", path)
			}
			out, _, err := execute(t, "", args...)
			if err != nil {
				t.Fatal(out, err)
			}
			if test.save {
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				out = string(data)
			}
			assertCompleteDiffValues(t, out, prefix)
		})
	}
}

func assertCompleteDiffValues(t *testing.T, out, prefix string) {
	t.Helper()
	var result resource.Object
	if jsoninput.Decode([]byte(out), &result) != nil || result.Str("outcome") != "updated" || result["verified"] != true || result["diff_complete"] != true {
		t.Fatal("diff output lost its write outcome or structured values", out)
	}
	var expected []resource.Object
	if err := jsoninput.Decode([]byte(`[{"field":"future.added","to":null},{"field":"future.changed","from":"present","to":null},{"field":"future.items","to":[{"ref":"keep","future_code":9007199254740993}]}]`), &expected); err != nil {
		t.Fatal(err)
	}
	expected = append(expected, resource.Object{"field": "title", "from": prefix + "Before", "to": prefix + "After"})
	diffs := resource.List(result["diff"])
	if len(diffs) != 1 || diffs[0].Str("gramps_id") != "S1" || !reflect.DeepEqual(resource.List(diffs[0]["changes"]), expected) {
		t.Fatal("diff hid long text, nulls, absent fields or array contents", out)
	}
}
