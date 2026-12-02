package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

func noteShowFixture(t *testing.T) ([]string, []string) {
	t.Helper()
	fake, base := recordServer(t)
	texts := []string{
		strings.Repeat("évidence 界 ", 25) + "\n  First ending.\x1b",
		strings.Repeat("A different paragraph. ", 15) + "\n\nSecond ending.",
	}
	for i, id := range []string{"N1", "N2"} {
		fake.Seed(t, "notes", resource.Object{"handle": strings.ToLower(id), "gramps_id": id, "type": "Research", "format": 1, "private": i == 0, "text": resource.Object{"string": texts[i], "tags": []any{}}})
	}
	return base, texts
}

func TestNotesShowTextRepeatsCompleteSingleViews(t *testing.T) {
	t.Parallel()
	base, _ := noteShowFixture(t)
	var singles []string
	for _, id := range []string{"N1", "N2"} {
		out, _, err := execute(t, "", append(slices.Clone(base), "notes", "show", id, "--format", "text")...)
		if err != nil || !strings.HasPrefix(out, id+" Research\n") || !strings.Contains(out, "ending.") || strings.ContainsRune(out, '\x1b') {
			t.Fatal("single note text was not complete", out, err)
		}
		singles = append(singles, out)
	}
	file := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(file, []byte("N2\nN1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, stdin, footer string
		args                []string
		want                []int
	}{
		{"two notes", "", "", []string{"N1", "N2"}, []int{0, 1}},
		{"file", "", "", []string{"@" + file}, []int{1, 0}},
		{"stdin repeats", "N2 N1 N2", "", []string{"@-"}, []int{1, 0, 1}},
		{"stdin single", "N1", "", []string{"@-"}, []int{0}},
		{"limited", "", "1 of 2 records, incomplete\nRead more with a larger --limit or --limit 0.", []string{"N1", "N2", "--limit", "1"}, []int{0}},
	} {
		t.Run(test.name, func(t *testing.T) {
			args := append(slices.Clone(base), "notes", "show")
			args = append(args, test.args...)
			out, _, err := execute(t, test.stdin, append(args, "--format", "text")...)
			var records []string
			for _, i := range test.want {
				records = append(records, singles[i])
			}
			want := strings.Join(records, "\n")
			if test.footer != "" {
				want += test.footer + "\n"
			}
			if err != nil || out != want {
				t.Fatal("batch note text differs from complete single views or lost selection metadata", out, err)
			}
		})
	}
}

func TestNotesShowExplicitDataKeepsFullStructuredValues(t *testing.T) {
	t.Parallel()
	base, texts := noteShowFixture(t)
	for _, test := range []struct {
		name string
		args []string
	}{
		{"json", []string{"--format", "json"}},
		{"jq", []string{"--format", "text", "--jq", "."}},
		{"stored records", []string{"--format", "text", "--result", "record"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			args := append(slices.Clone(base), "notes", "show", "N1", "N2")
			out, _, err := execute(t, "", append(args, test.args...)...)
			var result resource.Object
			if err != nil || jsoninput.Decode([]byte(out), &result) != nil || result["complete"] != true {
				t.Fatal("explicit note data lost its structure or completeness", out, err)
			}
			records := resource.List(result["records"])
			if len(records) != 2 {
				t.Fatal("explicit note data lost records", out)
			}
			for i, record := range records {
				text := record.Str("text")
				if test.name == "stored records" {
					text = record.Obj("text").Str("string")
				}
				if text != texts[i] {
					t.Fatal("explicit note data altered full text", out)
				}
			}
		})
	}
}
