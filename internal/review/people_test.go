package review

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

func TestPeopleSharesReadsWithoutSharingAuditScopes(t *testing.T) {
	fake := grampsfake.New(t)
	for i := 1; i <= 2; i++ {
		fake.SeedJSON(t, "people", fmt.Sprintf(`{"handle":"p%d","gramps_id":"I%d","primary_name":{"first_name":"Synthetic subject %d","citation_list":["c1"]},"family_list":["f1"],"event_ref_list":[{"ref":"e%d","role":"Primary"}],"birth_ref_index":0,"death_ref_index":-1}`, i, i, i, i))
		fake.SeedJSON(t, "events", fmt.Sprintf(`{"handle":"e%d","gramps_id":"E%d","type":"Birth","citation_list":[]}`, i, i))
	}
	fake.SeedJSON(t, "families", `{"handle":"f1","gramps_id":"F1","father_handle":"p1","mother_handle":"p2","event_ref_list":[{"ref":"shared","role":"Family"}]}`)
	fake.SeedJSON(t, "events", `{"handle":"shared","gramps_id":"ES","type":"Marriage","citation_list":[]}`)
	fake.SeedJSON(t, "citations", `{"handle":"c1","gramps_id":"C1","source_handle":"s1","page":"entry 1"}`)
	fake.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Shared synthetic register"}`)
	client := fake.Client()
	result, err := People(t.Context(), client, PeopleOptions{Refs: []string{"I2", "I1", "I2"}, Audit: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Records) != 3 || result.Records[0].Summary.Str("gramps_id") != "I2" || result.Records[1].Summary.Str("gramps_id") != "I1" || !reflect.DeepEqual(result.Records[0], result.Records[2]) {
		t.Fatal("input order or duplicate reference changed", result)
	}
	for i, other := range []string{"E1", "E2"} {
		body, err := resource.Encode(result.Records[i].Findings)
		var audit resource.Object
		if err == nil {
			err = jsoninput.Decode(body, &audit)
		}
		if err != nil || audit.Obj("inspected").Str("people") != "1" || audit.Obj("inspected").Str("events") != "2" || strings.Contains(string(body), `"gramps_id":"`+other+`"`) {
			t.Fatal("shared cache leaked another person's audit scope", i, audit, err)
		}
	}
	for _, record := range []struct{ collection, handle string }{{"families", "f1"}, {"sources", "s1"}} {
		reads := 0
		for _, req := range fake.Requests() {
			if req.Method != "GET" {
				t.Fatal("review sent a mutation", req.Method, req.Path)
			}
			if req.Path == "/api/"+record.collection+"/"+record.handle || req.Path == "/api/"+record.collection+"/" && slices.Contains(strings.Split(req.Query.Get("handles"), ","), record.handle) {
				reads++
			}
		}
		if reads != 1 {
			t.Errorf("shared %s/%s read %d times; want once", record.collection, record.handle, reads)
		}
	}
}
