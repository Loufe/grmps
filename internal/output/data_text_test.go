package output

import (
	"bytes"
	"encoding/json/jsontext"
	"reflect"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
)

func TestDataTextPreservesCompositeValues(t *testing.T) {
	for _, options := range []Options{
		{Format: "text", TextStyle: DataText},
		{Format: "text", Query: "."},
		{Format: "auto", Terminal: true, TextStyle: DataText},
	} {
		for _, body := range []string{
			`{"handle":"chosen","status_code":422,"errors_list":["invalid input"],"metadata":{"Capital":"retained"},"person":{"name":"Example","source_handle":"s1"},"date":{"raw":"source text","kind":"text","text":"display"},"empty":{},"null":null,"list":[],"future":9007199254740993}`,
			`[{"ref":"chosen","raw":"retain","name":"same","label":"same"},null,[],{}]`,
			`[]`, `{}`,
		} {
			formatter, err := New(options)
			if err != nil {
				t.Fatal(err)
			}
			var buffer bytes.Buffer
			if err := formatter.Write(t.Context(), &buffer, jsontext.Value(body)); err != nil {
				t.Fatal(err)
			}
			var before, after any
			if jsoninput.Decode(jsontext.Value(body), &before) != nil || jsoninput.Decode(buffer.Bytes(), &after) != nil || !reflect.DeepEqual(before, after) {
				t.Fatal("text output reinterpreted selected data", body, buffer.String())
			}
			if len(body) > 2 && !strings.Contains(buffer.String(), "\n  ") {
				t.Fatal("composite data was not indented", buffer.String())
			}
		}
	}
}

func TestDataTextKeepsReadableScalarEscaping(t *testing.T) {
	for _, query := range []string{"", "."} {
		for _, test := range []struct{ body, want string }{
			{`"A\nB\u001b"`, "A\\u000aB\\u001b\n"},
			{`9007199254740993`, "9007199254740993\n"},
			{`false`, "false\n"}, {`null`, "—\n"},
		} {
			formatter, err := New(Options{Format: "text", Query: query, TextStyle: DataText})
			if err != nil {
				t.Fatal(err)
			}
			var buffer bytes.Buffer
			if err := formatter.Write(t.Context(), &buffer, jsontext.Value(test.body)); err != nil || buffer.String() != test.want {
				t.Fatal("scalar text changed", test.body, buffer.String(), err)
			}
		}
	}
}

func TestDataTextPolicyDoesNotChangeJSONFormatting(t *testing.T) {
	formatter, err := New(Options{Format: "json", TextStyle: DataText})
	if err != nil {
		t.Fatal(err)
	}
	var buffer bytes.Buffer
	if err := formatter.Write(t.Context(), &buffer, jsontext.Value(`{"status_code":422}`)); err != nil || buffer.String() != "{\"status_code\":422}\n" {
		t.Fatal("data text policy changed explicit JSON", buffer.String(), err)
	}
}
