package cli

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func TestFamilyParentChangesPreserveChildEvidenceAndReciprocalLinks(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "families", `{"handle":"f1","gramps_id":"F1","father_handle":"p1","mother_handle":"p2","child_ref_list":[{"ref":"p4","frel":"Birth","mrel":"Birth","citation_list":["c1"],"future":9007199254740993}],"future":"family metadata"}`)
	for _, json := range []string{
		`{"handle":"p1","gramps_id":"I1","family_list":["keep","f1"],"future":"father metadata"}`,
		`{"handle":"p2","gramps_id":"I2","family_list":["f1"],"future":"mother metadata"}`,
		`{"handle":"p3","gramps_id":"I3","family_list":["other"]}`,
		`{"handle":"p4","gramps_id":"I4","parent_family_list":["f1"]}`,
	} {
		server.SeedJSON(t, "people", json)
	}
	before := server.Record(resource.Families, "f1")
	args := append(slices.Clone(base), "families", "set-parent", "F1", "--mother", "I3")
	out, _, err := execute(t, "", append(args, "--dry-run")...)
	if err != nil {
		t.Fatal(err)
	}
	var preview resource.Object
	if err := jsoninput.Decode([]byte(out), &preview); err != nil {
		t.Fatal(err)
	}
	if len(resource.List(preview["steps"])) != 1 || len(mutations(server.Requests())) != 0 || !reflect.DeepEqual(before, server.Record(resource.Families, "f1")) {
		t.Fatalf("preview planned person writes or wrote: %s", out)
	}
	out, _, err = execute(t, "", append(args, "--result", "record")...)
	assertParentChangeEvidence(t, server, before, out, err)
	start := len(server.Requests())
	if _, _, err := execute(t, "", args...); err != nil || len(mutations(server.Requests()[start:])) != 0 {
		t.Fatalf("repeated parent setting wrote: %v", err)
	}
	start = len(server.Requests())
	if _, _, err := execute(t, "", append(base, "families", "set-parent", "F1", "--father", "I3", "--mother", "I1")...); err != nil || len(mutations(server.Requests()[start:])) != 1 || fmt.Sprint(server.Record(resource.People, "p1")["family_list"]) != "[keep f1]" {
		t.Fatalf("swapping parents removed a retained family: %v", err)
	}
	if _, _, err := execute(t, "", append(base, "families", "set-parent", "F1", "--father=")...); err != nil || server.Record(resource.Families, "f1").Str("father_handle") != "" || fmt.Sprint(server.Record(resource.People, "p3")["family_list"]) != "[other]" {
		t.Fatalf("clearing a parent failed: %v", err)
	}
	start = len(server.Requests())
	for _, flags := range [][]string{{"--father", "I4"}, {"--father", "I1"}, {"--mother", "I999"}, {}} {
		if _, _, err := execute(t, "", append(append(append([]string{}, base...), "families", "set-parent", "F1"), flags...)...); err == nil || len(mutations(server.Requests()[start:])) != 0 {
			t.Fatalf("invalid parent edit wrote: %v, %v", flags, err)
		}
	}
	parent := server.Record(resource.People, "p1")
	parent["family_list"] = []string{"keep"}
	server.Seed(t, "people", parent)
	out, _, err = execute(t, "", append(base, "families", "set-parent", "F1", "--mother", "I1", "--result", "record")...)
	if err != nil || !strings.Contains(out, `"gramps_id":"F1"`) || fmt.Sprint(server.Record(resource.People, "p1")["family_list"]) != "[keep f1]" {
		t.Fatalf("reciprocal-only repair returned the wrong record or failed: %s, %v", out, err)
	}
}

func assertParentChangeEvidence(t *testing.T, server *grampsfake.Server, before resource.Object, out string, err error) {
	t.Helper()
	var family resource.Object
	if err != nil || jsoninput.Decode([]byte(out), &family) != nil || family.Str("gramps_id") != "F1" || family.Str("mother_handle") != "p3" || family.Str("_class") != "Family" || !reflect.DeepEqual(server.Record(resource.Families, "f1")["child_ref_list"], before["child_ref_list"]) || family.Str("future") != "family metadata" || fmt.Sprint(server.Record(resource.People, "p2")["family_list"]) != "[]" || server.Record(resource.People, "p2").Str("future") != "mother metadata" || fmt.Sprint(server.Record(resource.People, "p3")["family_list"]) != "[other f1]" {
		t.Fatalf("parent change lost evidence, metadata or reciprocal links: %s, %v", out, err)
	}
}
