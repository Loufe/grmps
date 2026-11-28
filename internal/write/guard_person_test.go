package write

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func TestInvalidPrimaryRejectsWholeExecutionBeforeWrites(t *testing.T) {
	for _, vital := range []string{"Birth", "Death"} {
		t.Run(vital, func(t *testing.T) {
			fake := grampsfake.New(t)
			fake.SeedJSON(t, "events", fmt.Sprintf(`{"handle":"claim","type":%q}`, vital))
			fake.SeedJSON(t, "people", `{"handle":"p","gender":2,"birth_ref_index":-1,"death_ref_index":-1,"event_ref_list":[{"ref":"claim","role":"Primary","future":"evidence"}]}`)
			before := fake.Record(resource.People, "p")
			field := "death_ref_index"
			if vital == "Death" {
				field = "birth_ref_index"
			}
			before[field] = 2
			fake.Seed(t, "people", before)
			after, _ := resource.Clone(before)
			after["gender"] = 1
			steps := []Step{{Type: resource.Notes, After: resource.Object{"handle": "n", "text": map[string]any{"string": "Planned evidence"}}}, {Type: resource.People, Before: before, After: after}}
			if _, err := testSession(t, fake.Writer()).Execute(t.Context(), steps); err == nil || !strings.Contains(err.Error(), "invalid") {
				t.Fatal("implicit vital choice was accepted", err)
			}
		})
	}
}

func TestUnsupportedPersonChoicesRejectWholePlanBeforeTypedWrites(t *testing.T) {
	for _, index := range []int{-1, 1} {
		t.Run(fmt.Sprint(index), func(t *testing.T) {
			fake := grampsfake.New(t)
			fake.SeedJSON(t, "events", `{"handle":"first","type":"Birth"}`)
			fake.SeedJSON(t, "events", `{"handle":"second","type":"Birth"}`)
			fake.SeedJSON(t, "people", fmt.Sprintf(`{"handle":"p","gender":2,"birth_ref_index":%d,"death_ref_index":-1,"event_ref_list":[{"ref":"first","role":"Primary"},{"ref":"second","role":"Primary"}]}`, index))
			before := fake.Record(resource.People, "p")
			after, _ := resource.Clone(before)
			after["gender"] = 1
			steps := []Step{{Type: resource.Notes, After: resource.Object{"handle": "new-note", "text": map[string]any{"string": "Do not create before refusal"}}}, {Type: resource.People, Before: before, After: after}}
			if _, err := testSession(t, fake.Writer()).Execute(t.Context(), steps); err == nil || !strings.Contains(err.Error(), "cannot preserve") {
				t.Fatal("unsupported person update accepted", err)
			}
			for _, request := range fake.Requests() {
				if request.Method != "GET" {
					t.Fatal("preflight refusal left partial writes", request)
				}
			}
		})
	}
}
