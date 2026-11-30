package resource

import (
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
)

func TestTextStyleUnicodeRangesAndNativeValues(t *testing.T) {
	for _, assignment := range []string{"bold=0:2", "italic=1:2=false", "underline=0:1", "strikethrough=0:1", "superscript=0:1", "subscript=0:1", "fontface=0:2=Sans", "fontsize=0:2=12", "fontcolor=0:2=#123456", "highlight=0:2=#eeeeee", "link=0:2=https://example.org/?q=a=b"} {
		style, err := ParseTextStyle("é界", assignment)
		if err != nil {
			t.Fatalf("valid style %s: %v", assignment, err)
		}
		text, err := Clone(Object{"string": "é界", "tags": []Object{style}})
		if err != nil || ValidateStyledText(text) != nil {
			t.Fatalf("style did not form valid native text: %v, %v", text, err)
		}
	}
	for _, assignment := range []string{"bold", "unknown=0:1", "bold=-1:2", "bold=2:2", "bold=0:3", "bold=0:1:2", "bold=0:1=yes", "fontsize=0:1=0", "fontsize=0:1=large", "fontface=0:1", "link=0:1="} {
		if _, err := ParseTextStyle("é界", assignment); err == nil {
			t.Fatalf("accepted invalid style %s", assignment)
		}
	}
}

func TestNoteTextUpdatesValidateMergedRangesAndPreserveMetadata(t *testing.T) {
	var before Object
	if err := jsoninput.Decode([]byte(`{"handle":"n1","type":"Research","future":9007199254740993,"text":{"string":"é界abc","future":"keep","tags":[{"name":"Bold","value":true,"ranges":[[0,5]],"future":"keep"}]}}`), &before); err != nil {
		t.Fatal(err)
	}
	notes := Notes
	if _, err := ApplyPatch(notes, before, Object{"text": Object{"string": "é界"}}); err == nil || !strings.Contains(err.Error(), "ranges") {
		t.Fatalf("shortening text retained invalid styles: %v", err)
	}
	after, err := ApplyPatch(notes, before, Object{"text": Object{"string": "é界abcd"}})
	if err != nil || after.Str("future") != "9007199254740993" || after.Obj("text").Str("future") != "keep" || List(after.Obj("text")["tags"])[0].Str("future") != "keep" {
		t.Fatalf("style metadata changed: %v, %v", after, err)
	}
	for _, ranges := range []string{`[[0]]`, `[[0,6]]`, `[[1.5,2]]`, `[[-1,2]]`, `[[2,2]]`, `[]`} {
		var text Object
		if err := jsoninput.Decode([]byte(`{"string":"é界","tags":[{"name":"Bold","value":true,"ranges":`+ranges+`}]}`), &text); err != nil {
			t.Fatal(err)
		}
		if err := ValidateStyledText(text); err == nil {
			t.Fatalf("accepted malformed ranges %s", ranges)
		}
	}
}

func TestMalformedStoredStylesReturnErrorsWithoutPanicking(t *testing.T) {
	for _, body := range []string{
		`{"tags":[]}`,
		`{"string":5,"tags":[]}`,
		`{"string":"é界","tags":{"name":"bold"}}`,
		`{"string":"é界","tags":["bold"]}`,
		`{"string":"é界","tags":[null]}`,
		`{"string":"é界","tags":[{"ranges":[[0,1]]}]}`,
		`{"string":"é界","tags":[{"name":7,"ranges":[[0,1]]}]}`,
		`{"string":"é界","tags":[{"name":"","ranges":[[0,1]]}]}`,
		`{"string":"é界","tags":[{"name":"bold","value":{"x":1},"ranges":[[0,1]]}]}`,
		`{"string":"é界","tags":[{"name":"bold","value":[1],"ranges":[[0,1]]}]}`,
		`{"string":"é界","tags":[{"name":"fontsize","value":1.5,"ranges":[[0,1]]}]}`,
		`{"string":"é界","tags":[{"name":"bold"}]}`,
		`{"string":"é界","tags":[{"name":"bold","ranges":null}]}`,
		`{"string":"é界","tags":[{"name":"bold","ranges":"0:1"}]}`,
		`{"string":"é界","tags":[{"name":"bold","ranges":[0,1]}]}`,
		`{"string":"é界","tags":[{"name":"bold","ranges":[[0,1,2]]}]}`,
		`{"string":"é界","tags":[{"name":"bold","ranges":[["0","1"]]}]}`,
		`{"string":"é界","tags":[{"name":"bold","ranges":[[null,1]]}]}`,
		`{"string":"é界","tags":[{"name":"bold","ranges":[[0,1e30]]}]}`,
		`{"string":"é界","tags":[{"name":"bold","ranges":[[-2,-1]]}]}`,
		`{"string":"é界","tags":[{"name":"bold","ranges":[[2,1]]}]}`,
		`{"string":"é界","tags":[{"name":"bold","ranges":[[0,3]]}]}`,
		`{"string":"é界","tags":[{"name":"bold","ranges":[[0,1]]},{"name":"italic","ranges":[[1,1]]}]}`,
	} {
		var text Object
		if err := jsoninput.Decode([]byte(body), &text); err != nil {
			t.Fatal(err)
		}
		if err := ValidateStyledText(text); err == nil {
			t.Errorf("ValidateStyledText accepted %s", body)
		}
		if err := normalizeTextStyles(text); err == nil {
			t.Errorf("normalizeTextStyles accepted %s", body)
		}
		var before Object
		if err := jsoninput.Decode([]byte(`{"handle":"n1","type":"Research","text":`+body+`}`), &before); err != nil {
			t.Fatal(err)
		}
		if _, err := ApplyPatch(Notes, before, Object{"text": Object{"future": "keep"}}); err == nil {
			t.Errorf("ApplyPatch kept malformed stored styles %s", body)
		}
	}
}

func TestNormalizeTextStylesUsesNativeOrder(t *testing.T) {
	var text Object
	if err := jsoninput.Decode([]byte(`{"string":"abcdef","tags":[{"name":"Custom","ranges":[[0,1]]},{"name":"fontsize","value":12,"ranges":[[0,1]]},{"name":"fontsize","value":9,"ranges":[[2,3]]},{"name":"Bold","value":true,"ranges":[[3,4]]},{"name":"bold","value":0,"ranges":[[1,2]]},{"name":"Italic","value":null,"ranges":[[1,2],[4,5]]},{"name":"italic","value":null,"ranges":[[1,2]]}]}`), &text); err != nil {
		t.Fatal(err)
	}
	if err := normalizeTextStyles(text); err != nil {
		t.Fatal(err)
	}
	data, err := Encode(text["tags"])
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(data)); got != `[{"name":"Custom","ranges":[[0,1]]},{"name":"bold","ranges":[[1,2]],"value":0},{"name":"bold","ranges":[[3,4]],"value":true},{"name":"italic","ranges":[[1,2]],"value":null},{"name":"italic","ranges":[[1,2],[4,5]],"value":null},{"name":"fontsize","ranges":[[2,3]],"value":9},{"name":"fontsize","ranges":[[0,1]],"value":12}]` {
		t.Fatal("styles not in StyledText.serialize order:", got)
	}
}
