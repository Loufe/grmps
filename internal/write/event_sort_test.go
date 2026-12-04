package write

import (
	"errors"
	"net/http"
	"testing"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/writetest"
)

func eventSortFake(t *testing.T) (*grampsfake.Server, Runtime) {
	t.Helper()
	fake := grampsfake.New(t)
	fake.SeedJSON(t, "events", `{"handle":"early","type":"Residence","date":{"sortval":100}}`)
	fake.SeedJSON(t, "events", `{"handle":"late","type":"Birth","date":{"sortval":200}}`)
	fake.SeedJSON(t, "people", `{"handle":"p","gender":2,"birth_ref_index":0,"death_ref_index":-1,"event_ref_list":[{"ref":"late","role":"Primary","future":"evidence"},{"ref":"early","role":"Primary"},{"ref":"late","role":"Witness"}]}`)
	return fake, NewRuntime(fake.Writer(), t.TempDir()+"/write.lock")
}

func puts(fake *grampsfake.Server) int {
	count := 0
	for _, request := range fake.Requests() {
		if request.Method == "PUT" {
			count++
		}
	}
	return count
}

func TestSortEventsMovesSelectionsWithTheirReferences(t *testing.T) {
	fake, runtime := eventSortFake(t)
	options := EventSort{Kind: resource.People, Ref: "p", Review: Review{DryRun: true}}
	preview, err := runtime.SortEvents(t.Context(), options)
	if err != nil || preview.Preview == nil || puts(fake) != 0 {
		t.Fatal("dry run wrote or failed", preview, err)
	}
	options.Review = Review{Expect: preview.Preview.(StepsPreview).ReviewHash}
	result, err := runtime.SortEvents(t.Context(), options)
	if err != nil || result.Outcome.Outcome != "updated" || puts(fake) != 1 {
		t.Fatal(result, err)
	}
	stored := fake.Record(resource.People, "p")
	refs := resource.List(stored["event_ref_list"])
	if refs[0].Str("ref") != "early" || refs[1].Str("future") != "evidence" || refs[2].Str("role") != "Witness" || stored.Str("birth_ref_index") != "1" {
		t.Fatal("sort lost its order, evidence or selection", stored)
	}
	if _, err := runtime.SortEvents(t.Context(), options); !hasCode(err, fault.StaleReviewCode) {
		t.Fatal("stale event sort preview was accepted", err)
	}
	options.Review = Review{DryRun: true}
	noOpPreview, err := runtime.SortEvents(t.Context(), options)
	if err != nil || noOpPreview.Preview == nil {
		t.Fatal("no-op preview failed", noOpPreview, err)
	}
	options.Review = Review{Expect: noOpPreview.Preview.(StepsPreview).ReviewHash}
	again, err := runtime.SortEvents(t.Context(), options)
	if err != nil || again.Outcome.Outcome != "unchanged" || puts(fake) != 1 {
		t.Fatal("sorted references were written again", again, err)
	}
}

func hasCode(err error, code fault.Code) bool {
	var classified *fault.Error
	return errors.As(err, &classified) && classified.Code == code
}

func TestSortEventsRefusesAVitalReselectionInTheDryRun(t *testing.T) {
	// Both references are Primary births: the server would select the
	// earlier one once it is first, not the reviewed one.
	fake, runtime := eventSortFake(t)
	fake.SeedJSON(t, "events", `{"handle":"early","type":"Birth","date":{"sortval":100}}`)
	if _, err := runtime.SortEvents(t.Context(), EventSort{Kind: resource.People, Ref: "p", Review: Review{DryRun: true}}); !hasCode(err, fault.InvalidInputCode) {
		t.Fatal("dry run accepted a vital reselection", err)
	}
}

func TestSortEventsRefusesAnOwnerChangedSinceItWasRead(t *testing.T) {
	fake, runtime := eventSortFake(t)
	options := EventSort{Kind: resource.People, Ref: "p", Review: Review{DryRun: true}}
	preview, err := runtime.SortEvents(t.Context(), options)
	if err != nil || preview.Preview == nil {
		t.Fatal("preview failed", preview, err)
	}
	options.Review = Review{Expect: preview.Preview.(StepsPreview).ReviewHash}
	fake.Override("GET /api/events/{$}", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		changed := fake.Record(resource.People, "p")
		changed["gender"] = 1
		fake.Seed(t, "people", changed)
		next(w, r)
	})
	_, err = runtime.SortEvents(t.Context(), options)
	if !hasCode(err, fault.StaleReviewCode) || puts(fake) != 0 {
		t.Fatal("stale owner was overwritten", err, writetest.RequestCalls(fake))
	}
}
