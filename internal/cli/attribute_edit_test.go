package cli

import (
	"strings"
	"testing"
)

func TestAttributeEditsAndNamedTagsPreserveEvidence(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "tags", `{"handle":"t1","name":"Reviewed"}`)
	server.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","primary_name":{"first_name":"Maria"},"tag_list":[],"attribute_list":[{"_class":"Attribute","type":"Occupation","value":"Old","private":true,"citation_list":["c1"],"future":9007199254740993},{"_class":"Attribute","type":"Other","value":"Keep"}]}`)
	out, _, err := execute(t, "", append(base, "people", "edit", "I1", "--attribute", "Occupation=Weaver", "--add", "tag_list=name:Reviewed", "--result", "record")...)
	if err != nil || !strings.Contains(out, `"value":"Weaver"`) || !strings.Contains(out, `"private":true`) || !strings.Contains(out, `"citation_list":["c1"]`) || !strings.Contains(out, `9007199254740993`) || !strings.Contains(out, `"tag_list":["t1"]`) {
		t.Fatalf("attribute/tag edit lost data: %s %v", out, err)
	}
	start := len(server.Requests())
	out, _, err = execute(t, "", append(base, "people", "edit", "I1", "--attribute", "Occupation=Weaver", "--remove-attribute", "Missing")...)
	if err != nil || !strings.Contains(out, `"outcome":"unchanged"`) || len(mutations(server.Requests()[start:])) > 0 {
		t.Fatalf("no-op sent writes: %s %v", out, err)
	}
	server.SeedJSON(t, "tags", `{"handle":"t2","name":"Reviewed"}`)
	if _, _, err = execute(t, "", append(base, "people", "edit", "I1", "--add", "tag_list=name:Reviewed")...); err == nil || !strings.Contains(err.Error(), "multiple tags") {
		t.Fatalf("ambiguous tag accepted: %v", err)
	}
	server.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Task","attribute_list":[{"type":"Status","value":"Open"},{"type":"Status","value":"Done"}]}`)
	start = len(server.Requests())
	if _, _, err = execute(t, "", append(base, "sources", "edit", "S1", "--attribute", "Status=Blocked")...); err == nil || !strings.Contains(err.Error(), "multiple attributes") || len(mutations(server.Requests()[start:])) > 0 {
		t.Fatalf("duplicate attribute changed: %v", err)
	}
	out, _, err = execute(t, "", append(base, "tags", "get", "name:Missing")...)
	if err == nil || !strings.Contains(err.Error(), "no tag named") {
		t.Fatalf("missing name unclear: %s %v", out, err)
	}
}
