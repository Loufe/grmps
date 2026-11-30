package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/resource"
)

func TestPlaceFriendlyFieldsPreserveNameMetadataAndComposeByLeaf(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "places", `{"handle":"place","gramps_id":"P1","title":"Full display label","name":{"value":"Before","lang":"en","date":{"text":"Original date"},"future":9007199254740993},"alt_names":[{"value":"Retained alternate"}],"future":"owner"}`)
	before := fake.Record(resource.Places, "place")
	executeImport(t, base, "places", "edit", "P1", "--input", `{"name":{"value":"Input","lang":"it"}}`, "--name", "Typed", "--language", "fr", "--name-date", "before 1900", "--code", "ABC", "--set", "name.value=Final")
	stored := fake.Record(resource.Places, "place")
	name := stored.Obj("name")
	if name.Str("value") != "Final" || name.Str("lang") != "fr" || dates.DateText(name.Obj("date")) != "before 1900" || name.Str("future") != "9007199254740993" || stored.Str("title") != before.Str("title") || stored.Str("code") != "ABC" || !reflect.DeepEqual(stored["alt_names"], before["alt_names"]) {
		t.Fatal("place friendly fields lost leaf precedence or retained metadata", stored)
	}
	executeImport(t, base, "places", "edit", "P1", "--name-date", "")
	if dates.DateText(fake.Record(resource.Places, "place").Obj("name").Obj("date")) != "" {
		t.Fatal("empty name date did not clear its historical validity")
	}
}

func TestNoteEditComposesInputStylesAndTypedText(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name, input, wantStyle string
		sets                   []string
	}{
		{"replace input styles", `{"format":1,"text":{"tags":[{"name":"italic","value":null,"ranges":[[0,1]]}]}}`, "italic", nil},
		{"clear input styles", `{"format":1,"text":{"tags":[]}}`, "", nil},
		{"ordered sets clear styles", `{"format":1,"text":{"tags":[{"name":"italic","value":null,"ranges":[[0,1]]}]}}`, "", []string{"text.string=First", "text.string=Last", "text.tags=[]"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			server, base := recordServer(t)
			server.SeedJSON(t, "notes", `{"handle":"n1","gramps_id":"N1","format":1,"text":{"string":"Before","tags":[{"name":"bold","value":1,"ranges":[[0,2]]}],"future":9007199254740993}}`)
			args := append(slices.Clone(base), "notes", "edit", "N1", "--input", test.input, "--text", "Typed", "--preformatted=false", "--result", "record")
			for _, set := range test.sets {
				args = append(args, "--set", set)
			}
			out, _, err := execute(t, "", args...)
			if err != nil {
				t.Fatal(err, out)
			}
			note := server.Record(resource.Notes, "n1")
			wantText := "Typed"
			if len(test.sets) > 0 {
				wantText = "Last"
			}
			styles := resource.List(note.Obj("text")["tags"])
			if note.Str("format") != "0" || note.Obj("text").Str("string") != wantText || note.Obj("text").Str("future") != "9007199254740993" {
				t.Fatal("composed note lost text, zero override or unknown exact value", note)
			}
			if test.wantStyle == "" && len(styles) != 0 || test.wantStyle != "" && (len(styles) != 1 || styles[0].Str("name") != test.wantStyle || styles[0]["value"] != nil) {
				t.Fatal("typed text discarded the input's style replacement", note)
			}
		})
	}
}

func TestFriendlyEditsPreserveMetadataAndPrecedence(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "notes", `{"handle":"n1","gramps_id":"N1","type":"Research","text":{"string":"Old","tags":[{"name":"bold","value":true,"ranges":[[0,2]],"future":"keep"}],"future":9007199254740993},"future":"keep"}`)
	file := filepath.Join(t.TempDir(), "text.txt")
	if err := os.WriteFile(file, []byte("  New text\n"), 0600); err != nil {
		t.Fatal(err)
	}
	out, _, err := execute(t, "", append(base, "notes", "edit", "N1", "--text", "@"+file, "--type", "Transcript", "--result", "record")...)
	if err != nil || !strings.Contains(out, `"string":"  New text\n"`) || !strings.Contains(out, `9007199254740993`) || !strings.Contains(out, `"future":"keep"`) {
		t.Fatalf("note lost text/style/metadata: %s %v", out, err)
	}
	server.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","primary_name":{"first_name":"Before","surname_list":[{"surname":"Sample","primary":true,"prefix":"de","future":"keep"}]},"gender":2,"future":"keep"}`)
	out, _, err = execute(t, "", append(base, "people", "edit", "I1", "--input", `{"primary_name":{"first_name":"Input"}}`, "--given", "Typed", "--set", "primary_name.first_name=Last", "--result", "record")...)
	if err != nil || !strings.Contains(out, `"first_name":"Last"`) || !strings.Contains(out, `"prefix":"de"`) {
		t.Fatalf("person precedence/metadata: %s %v", out, err)
	}
	server.SeedJSON(t, "places", `{"handle":"l1","gramps_id":"P1","title":"Sampletown"}`)
	server.SeedJSON(t, "events", `{"handle":"e1","gramps_id":"E1","type":"Birth","future":"keep"}`)
	out, _, err = execute(t, "", append(base, "events", "edit", "E1", "--date", "about 1880", "--place", "P1", "--description", "Register", "--result", "record")...)
	if err != nil || !strings.Contains(out, `"place":"l1"`) || !strings.Contains(out, `"description":"Register"`) {
		t.Fatalf("event conveniences: %s %v", out, err)
	}
	if _, _, err = execute(t, "", append(base, "people", "update", "I1", "--set", "gender=male")...); err == nil {
		t.Fatal("removed update interface survived")
	}
}
