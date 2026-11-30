package write

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/observe"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func TestDecodeNoteEntitiesMovesStyleRangesByCharacters(t *testing.T) {
	var text resource.Object
	// "Éloïse" checks character rather than byte offsets; bold covers "wife",
	// italic spans the whole text, link starts inside an entity.
	body := `{"string":"Éloïse Robert&apos;s wife &amp; Anne &notit; &#233;","tags":[{"name":"bold","ranges":[[21,25]]},{"name":"italic","ranges":[[0,51]]}]}`
	if err := jsoninput.Decode([]byte(body), &text); err != nil {
		t.Fatal(err)
	}
	after, fragments, err := decodeNoteEntities(text)
	if err != nil {
		t.Fatal(err)
	}
	if after.Str("string") != "Éloïse Robert's wife & Anne &notit; é" || len(fragments) != 3 {
		t.Fatal("wrong decoding", after.Str("string"), fragments)
	}
	runes := []rune(after.Str("string"))
	tags := resource.List(after["tags"])
	bold := tags[0]["ranges"].([]any)[0].([]any)
	if fmt.Sprint(bold) != "[16 20]" || string(runes[16:20]) != "wife" {
		t.Fatal("bold range did not follow its text", bold)
	}
	italic := tags[1]["ranges"].([]any)[0].([]any)
	if fmt.Sprint(italic) != "[0 37]" || len(runes) != 37 {
		t.Fatal("whole-text range did not shrink with the text", italic, len(runes))
	}
	if !strings.Contains(text.Str("string"), "&apos;") {
		t.Fatal("decoding modified the reviewed original")
	}
	text["tags"] = []any{map[string]any{"name": "link", "ranges": []any{[]any{json.Number("15"), json.Number("20")}}}}
	if _, _, err := decodeNoteEntities(text); err == nil || !strings.Contains(err.Error(), "inside entity") {
		t.Fatal("ambiguous boundary was moved", err)
	}
}

func TestDecodeNoteEntitiesMatchesTerminatedAuditEntities(t *testing.T) {
	for _, test := range []struct{ text, want string }{
		{"Studio &copy 1900", "Studio &copy 1900"},
		{"Studio &copy; 1900", "Studio © 1900"},
		{"Caf&#233; &#xE9;t&#XE9; &#0;", "Café été &#0;"},
	} {
		text := resource.Object{"string": test.text, "tags": []any{}}
		after, fragments, err := decodeNoteEntities(text)
		if err != nil || after.Str("string") != test.want || len(fragments) != len(resource.HTMLEntities(test.text)) {
			t.Errorf("decodeNoteEntities(%q) = %q, %v, %v; want %q", test.text, after.Str("string"), fragments, err, test.want)
		}
	}
}

func TestDecodeNoteEntitiesRefusesMalformedStyles(t *testing.T) {
	for _, tags := range []string{`[{"name":"bold","ranges":[[0]]}]`, `[{"name":"bold","ranges":[["0","1"]]}]`, `[{"name":"bold","ranges":[[3,1]]}]`, `[{"name":"bold","ranges":[[0,99]]}]`, `["bold"]`, `[{"ranges":[[0,1]]}]`} {
		var text resource.Object
		if err := jsoninput.Decode([]byte(`{"string":"Anne &amp; Robert","tags":`+tags+`}`), &text); err != nil {
			t.Fatal(err)
		}
		if _, _, err := decodeNoteEntities(text); err == nil {
			t.Errorf("malformed styles %s were moved", tags)
		}
	}
}

func seedEntityNotes(t *testing.T) *grampsfake.Server {
	fake := grampsfake.New(t)
	fake.SeedJSON(t, "notes", `{"handle":"n1","gramps_id":"N1","type":"Research","text":{"string":"A &amp; B","tags":[]}}`)
	fake.SeedJSON(t, "notes", `{"handle":"n2","gramps_id":"N2","type":"Research","text":{"string":"C &amp; D","tags":[]}}`)
	return fake
}

func TestNoteNormalizationChecksEveryOriginalBeforeTheFirstWrite(t *testing.T) {
	fake := seedEntityNotes(t)
	writer := fake.Writer()
	client := writer.Client()
	plan, err := prepareNoteNormalization(t.Context(), client, NoteNormalizeOptions{Refs: []string{"N1", "N2"}, DecodeEntities: true})
	if err != nil || len(plan.Changes) != 2 {
		t.Fatal(plan, err)
	}
	changed := fake.Record(resource.Notes, "n2")
	changed["type"] = "Transcript"
	fake.Seed(t, "notes", changed)
	if _, err := normalizeNotes(t.Context(), testSession(t, writer), plan); err == nil || !strings.Contains(err.Error(), "no write sent") {
		t.Fatal("a note changed since preparation did not stop the batch before its first write", err)
	}
	for _, request := range fake.Requests() {
		if request.Method != "GET" {
			t.Fatal("normalization wrote before checking every original", request)
		}
	}
	if fake.Record(resource.Notes, "n1").Obj("text").Str("string") != "A &amp; B" {
		t.Fatal("the first note was normalized")
	}
}

func TestNoteNormalizationReportsEachStepOnce(t *testing.T) {
	fake := seedEntityNotes(t)
	writer := fake.Writer()
	client := writer.Client()
	plan, err := prepareNoteNormalization(t.Context(), client, NoteNormalizeOptions{Refs: []string{"N1", "N2"}, DecodeEntities: true})
	if err != nil {
		t.Fatal(err)
	}
	progress := []string{}
	ctx := observe.With(context.Background(), func(event observe.Event) {
		if event.Kind == "progress" {
			progress = append(progress, event.Message)
		}
	})
	result, err := normalizeNotes(ctx, testSession(t, writer), plan)
	if err != nil || result.Value.(BatchProgress).Completed != 2 {
		t.Fatal(result, err)
	}
	if len(progress) != 2 || !strings.HasPrefix(progress[0], "Step 1/2: ") || !strings.HasPrefix(progress[1], "Step 2/2: ") {
		t.Fatalf("progress was not reported once per note: %q", progress)
	}
	if fake.Record(resource.Notes, "n2").Obj("text").Str("string") != "C & D" {
		t.Fatal("the second note was not normalized")
	}
}
