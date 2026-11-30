package cli

import (
	"strings"
	"testing"
)

func TestNamedTagBatchGetRetainsRepeatedReferences(t *testing.T) {
	fake, base := recordServer(t)
	fake.SeedJSON(t, "tags", `{"handle":"tag1","name":"Research/Review, 2026"}`)
	out, _, err := execute(t, "", append(base, "tags", "get", "name:Research/Review, 2026", "handle:tag1")...)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"count":2`) || strings.Count(out, `"handle":"tag1"`) != 2 {
		t.Fatal("batch read dropped a repeated resolved tag", out)
	}
}

func TestNamedTagJSONInputResolvesBeforeMutation(t *testing.T) {
	fake, base := recordServer(t)
	fake.SeedJSON(t, "tags", `{"handle":"tag1","name":"Reviewed"}`)
	fake.SeedJSON(t, "people", `{"handle":"person1","gramps_id":"I1","primary_name":{"first_name":"Synthetic","surname_list":[]},"tag_list":[]}`)
	out, _, err := execute(t, "", append(base, "people", "edit", "I1", "--input", `{"tag_list":["name:Reviewed"]}`, "--dry-run")...)
	if err != nil || !strings.Contains(out, `"tag1"`) || len(mutations(fake.Requests())) != 0 {
		t.Fatal("JSON name reference was not resolved without writing", out, err)
	}
}
