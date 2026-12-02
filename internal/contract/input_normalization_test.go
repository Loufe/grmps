package contract_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/cli"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

// TestNativeInputNormalizationGaps documents the input the pinned server
// drops, coerces or fails on instead of rejecting with a 400, which is why
// schema.Validate refuses it. A failure here means upstream changed the
// behaviour; review the matching client check and the server-gap list.
func TestNativeInputNormalizationGaps(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	for _, tc := range []struct {
		kind                 resource.Type
		input, field, stored string
	}{
		{resource.Families, `{"complete":1}`, "complete", "0"},
		{resource.Events, `{"date":{"dateval":[1,1,1900,false],"year":1850}}`, "date.year", "1900"},
		{resource.People, `{"gender":1.0}`, "gender", "1.0"},
		{resource.Notes, `{"format":2,"text":{"string":"Synthetic"}}`, "format", "2"},
		{resource.People, `{"lds_ord_list":[{"famc":false}]}`, "famc", ""},
		{resource.Events, `{"type":{"value":1,"string":""}}`, "type", ""},
	} {
		t.Run(tc.kind.Name+tc.input, func(t *testing.T) {
			response, err := s.writer.Do(t.Context(), gramps.Request{Method: "POST", Path: tc.kind.Name + "/", Body: []byte(tc.input)})
			if tc.field == "type" {
				// A native type object without _class is a server error, not a 400.
				if err == nil || !strings.Contains(err.Error(), "HTTP 500") {
					t.Fatal("pinned API no longer fails on a type object without _class", err)
				}
			} else {
				var created []resource.Object
				if err != nil || jsoninput.Decode(response.Body, &created) != nil || len(created) != 1 {
					t.Fatal("pinned API no longer accepts the input", err)
				}
				stored := s.stored(t, tc.kind, created[0].Obj("new").Str("handle"))
				var got string
				switch tc.field {
				case "date.year":
					got = stored.Obj("date").Str("year")
				case "famc":
					got = resource.List(stored["lds_ord_list"])[0].Str("famc")
				default:
					got = stored.Str(tc.field)
				}
				if got != tc.stored {
					t.Fatal("pinned API no longer drops or coerces the input", tc.field, got)
				}
			}
			var output, diagnostics bytes.Buffer
			args := append(append([]string{}, s.base...), tc.kind.Name, "create", "--input", tc.input)
			if err := cli.Run(t.Context(), "contract-test", args, cli.Streams{In: strings.NewReader(""), Out: &output, Err: &diagnostics}, s.env); cli.ExitCode(err) != cli.ExitUsage {
				t.Fatal("CLI sent input the server would drop or coerce", err, output.String())
			}
		})
	}
}

// TestNativeIncompleteReplacementClearsOmittedFields documents that the
// pinned server completes an incomplete PUT body with defaults, clearing the
// fields it omits, which is why api PUT refuses such a body
// (native.CheckReplacement). A failure means upstream changed the behaviour;
// review the check and the incomplete-replacements server gap.
func TestNativeIncompleteReplacementClearsOmittedFields(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	response, err := s.writer.Do(t.Context(), gramps.Request{Method: "POST", Path: "sources/", Body: []byte(`{"title":"Synthetic register","author":"Synthetic clerk"}`)})
	var created []resource.Object
	if err != nil || jsoninput.Decode(response.Body, &created) != nil || len(created) != 1 {
		t.Fatal("source creation failed", err)
	}
	handle := created[0].Obj("new").Str("handle")
	body := `{"handle":"` + handle + `","gramps_id":"` + created[0].Obj("new").Str("gramps_id") + `","title":"Synthetic register"}`
	var output, diagnostics bytes.Buffer
	args := append(append([]string{}, s.base...), "api", "PUT", "sources/"+handle, "--data", body)
	if err := cli.Run(t.Context(), "contract-test", args, cli.Streams{In: strings.NewReader(""), Out: &output, Err: &diagnostics}, s.env); err == nil || s.stored(t, resource.Sources, handle).Str("author") != "Synthetic clerk" {
		t.Fatal("api PUT sent a replacement missing a stored field", err, output.String())
	}
	if _, err := s.writer.Do(t.Context(), gramps.Request{Method: "PUT", Path: "sources/" + handle, Body: []byte(body)}); err != nil {
		t.Fatal("pinned API no longer accepts an incomplete replacement", err)
	}
	if author := s.stored(t, resource.Sources, handle).Str("author"); author != "" {
		t.Fatal("pinned API no longer clears a field the replacement omits", author)
	}
}
