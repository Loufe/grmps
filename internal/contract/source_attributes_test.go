package contract_test

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/cli"
	"github.com/Loufe/grmps/internal/resource"
)

func TestNativeSourceAttributeSchemaContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	source := s.command(t, "", "sources", "create", "--title", "Synthetic institutional website", "--attribute", "Original URL=https://example.org/source")
	citation := s.command(t, "", "citations", "create", "--source", source.Obj("result").Str("handle"), "--page", "Contact section", "--attribute", "Original URL=https://example.org/contact")
	for _, tc := range []struct {
		kind   resource.Type
		record resource.Object
	}{{resource.Sources, source}, {resource.Citations, citation}} {
		t.Run(tc.kind.Name, func(t *testing.T) {
			handle := tc.record.Obj("result").Str("handle")
			before := s.stored(t, tc.kind, handle)
			attributes := resource.List(before["attribute_list"])
			if tc.record["verified"] != true || len(attributes) != 1 || attributes[0]["note_list"] != nil || attributes[0]["citation_list"] != nil {
				t.Fatal("native source attribute has an unexpected shape", before)
			}
			for _, field := range []string{"note_list", "citation_list"} {
				var output, diagnostics bytes.Buffer
				args := append(append([]string{}, s.base...), tc.kind.Name, "edit", handle, "--input", `{"attribute_list":[{"type":"Original URL","value":"https://example.org/changed","private":false,"`+field+`":[]}]}`)
				err := cli.Run(t.Context(), "contract-test", args, cli.Streams{In: strings.NewReader(""), Out: &output, Err: &diagnostics}, s.env)
				if cli.ExitCode(err) != cli.ExitUsage || !strings.Contains(err.Error(), field) || !reflect.DeepEqual(before, s.stored(t, tc.kind, handle)) {
					t.Fatal("server rejection of an unsupported evidence field was not invalid input", field, err, output.String(), diagnostics.String())
				}
			}
			selector, err := resource.ItemSelector(attributes[0])
			if err != nil {
				t.Fatal(err)
			}
			result := s.command(t, "", tc.kind.Name, "edit-item", handle, "--list", "attribute_list", "--select", selector, "--set", "value=https://example.org/updated")
			stored := s.stored(t, tc.kind, handle)
			updated := resource.List(stored["attribute_list"])
			if result["verified"] != true || len(updated) != 1 || updated[0].Str("value") != "https://example.org/updated" || updated[0].Str("type") != attributes[0].Str("type") || updated[0]["private"] != attributes[0]["private"] {
				t.Fatal("valid source attribute edit lost native metadata", stored)
			}
		})
	}
}
