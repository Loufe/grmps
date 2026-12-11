package cli

import (
	"slices"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

func TestAuditNoteTypeVariantIdentityTracksSpellings(t *testing.T) {
	t.Parallel()
	fake, base := auditServer(t, false)
	fake.SeedJSON(t, "notes", `{"handle":"n1","gramps_id":"N1","type":"Source text","text":{"string":"Register entry","tags":[]}}`)
	fake.SeedJSON(t, "notes", `{"handle":"n2","gramps_id":"N2","type":"source text","text":{"string":"Census row","tags":[]}}`)
	run := func() []resource.Object {
		t.Helper()
		out, _, err := execute(t, "", append(slices.Clone(base), "audit", "run", "--all", "--rule", "note-type-variant")...)
		var result resource.Object
		if err != nil || jsoninput.Decode([]byte(out), &result) != nil {
			t.Fatal(out, err)
		}
		return resource.List(result["records"])
	}
	findings := run()
	if len(findings) != 1 {
		t.Fatal("variant spellings not reported", findings)
	}
	id := findings[0].Str("id")
	fake.SeedJSON(t, "notes", `{"handle":"n3","gramps_id":"N3","type":"Source text","text":{"string":"Parish entry","tags":[]}}`)
	if result := run(); len(result) != 1 || result[0].Str("id") != id {
		t.Fatal("another note of the same spelling changed the finding's identity", result)
	}
	fake.SeedJSON(t, "notes", `{"handle":"n4","gramps_id":"N4","type":"Source  Text","text":{"string":"Burial entry","tags":[]}}`)

	if result := run(); len(result) != 1 || result[0].Str("id") == id {
		t.Fatal("a new spelling did not change the finding's identity", result)
	}
}

func TestAuditNoteDuplicatesIgnoreTypeSpacing(t *testing.T) {
	t.Parallel()
	fake, base := auditServer(t, false)
	text := `"text":{"string":"Baptism of Anne Example, daughter of Robert Example and Mary Sample, in the synthetic parish register.","tags":[]}`
	fake.SeedJSON(t, "people", `{"handle":"p","gramps_id":"I1","note_list":["n1","n2"]}`)
	fake.SeedJSON(t, "notes", `{"handle":"n1","gramps_id":"N1","type":"Source text",`+text+`}`)
	fake.SeedJSON(t, "notes", `{"handle":"n2","gramps_id":"N2","type":"Source  text",`+text+`}`)
	out, _, err := execute(t, "", append(base, "audit", "run", "--subject", "person:I1", "--rule", "note-duplicate")...)
	var result resource.Object
	if err != nil || jsoninput.Decode([]byte(out), &result) != nil {
		t.Fatal(out, err)
	}
	if findings := resource.List(result["records"]); len(findings) != 1 || len(resource.List(findings[0]["records"])) != 2 {
		t.Fatal("notes whose types differ only by spacing were not compared", out)
	}
}
