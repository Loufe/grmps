package cli

import (
	"reflect"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func TestRecordConvenienceBuildersMatchDecodedJSON(t *testing.T) {
	t.Parallel()
	for _, record := range []resource.Object{resource.NewNote("Research", "Text", []string{"tag"}), resource.NewPersonName("Given", "Surname", "Birth Name")} {
		canonical, err := resource.Clone(record)
		if err != nil || !reflect.DeepEqual(record, canonical) {
			t.Fatal("builder needs normalization", record, canonical, err)
		}
	}
}

func TestMalformedStoredListsStopPlanningBeforeWrites(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		record string
		args   []string
		field  string
	}{
		{`{"handle":"p","gramps_id":"I1","event_ref_list":null}`, []string{"people", "clear-primary", "I1", "--primary", "birth"}, "event_ref_list"},
		{`{"handle":"p","gramps_id":"I1","primary_name":{"first_name":"Old","surname_list":[]},"alternate_names":[false]}`, []string{"people", "edit", "I1", "--alternate-name", "Other|Name"}, "alternate_names"},
	} {
		t.Run(tc.args[1], func(t *testing.T) {
			fake, base := recordServer(t)
			fake.SeedJSON(t, "people", tc.record)
			if _, _, err := execute(t, "", append(base, tc.args...)...); err == nil || !strings.Contains(err.Error(), tc.field) {
				t.Fatal("malformed stored list was not identified", err)
			}
			if len(mutations(fake.Requests())) != 0 {
				t.Fatal("rejected plan wrote to the server")
			}
		})
	}
}
