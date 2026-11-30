package cli

import (
	"fmt"
	"maps"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func TestShowManyPeopleCollectsDistinctLinkedRecordsAcrossAllRoots(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	for i := range 3 {
		fake.SeedJSON(t, "people", fmt.Sprintf(`{"handle":"root%d","primary_name":{"first_name":"Root %d"},"family_list":["family%d"],"event_ref_list":[{"ref":"event%d","role":"Primary"},{"ref":"event%d","role":"Witness"}],"note_list":["note%d"]}`, i, i, i, i, i, i))
		fake.SeedJSON(t, "people", fmt.Sprintf(`{"handle":"child%d","primary_name":{"first_name":"Child %d"}}`, i, i))
		fake.SeedJSON(t, "families", fmt.Sprintf(`{"handle":"family%d","father_handle":"root%d","child_ref_list":[{"ref":"child%d","frel":"Birth","mrel":"Adopted"}],"event_ref_list":[{"ref":"event%d","role":"Family"}]}`, i, i, i, i))
		fake.SeedJSON(t, "events", fmt.Sprintf(`{"handle":"event%d","place":"place%d","citation_list":["citation%d"]}`, i, i, i))
		fake.SeedJSON(t, "places", fmt.Sprintf(`{"handle":"place%d","title":"Town %d"}`, i, i))
		fake.SeedJSON(t, "citations", fmt.Sprintf(`{"handle":"citation%d","source_handle":"source%d","page":"%d"}`, i, i, i))
		fake.SeedJSON(t, "sources", fmt.Sprintf(`{"handle":"source%d","title":"Register %d","reporef_list":[{"ref":"repo%d","call_number":"A%d"}]}`, i, i, i, i))
		fake.SeedJSON(t, "repositories", fmt.Sprintf(`{"handle":"repo%d","name":"Archive %d"}`, i, i))
		fake.SeedJSON(t, "notes", fmt.Sprintf(`{"handle":"note%d","text":{"string":"Context %d"}}`, i, i))
	}
	result := executeImport(t, base, "people", "show", "handle:root2", "handle:root0", "handle:root1", "handle:root2")
	views := resource.List(result["records"])
	for i, index := range []int{2, 0, 1, 2} {
		view := views[i]
		events := resource.List(view.Obj("events")["records"])
		if view.Str("name") != fmt.Sprintf("Root %d", index) || len(events) != 2 || events[1].Obj("reference").Str("role") != "Witness" || events[0].Obj("event").Obj("place").Str("name") != fmt.Sprintf("Town %d", index) || resource.List(events[0].Obj("event")["evidence"])[0].Obj("source").Str("title") != fmt.Sprintf("Register %d", index) {
			t.Fatal("cross-root batching changed order, roles or evidence", view)
		}
	}
	assertResearchBatches(t, commandRequests(fake.Requests()), map[string]int{"people": 2, "families": 1, "events": 1, "places": 1, "citations": 1, "sources": 1, "repositories": 1, "notes": 1})
}

func TestShowManyFamiliesApplyEachSectionBoundBeforeCombinedReads(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	for i := range 3 {
		fake.SeedJSON(t, "families", fmt.Sprintf(`{"handle":"family%d","father_handle":"unread-father","child_ref_list":[{"ref":"child%d","future":9007199254740993},{"ref":"unread-child"}],"event_ref_list":[{"ref":"event%d"},{"ref":"unread-event"}],"citation_list":["citation%d","unread-citation"],"note_list":["note%d","unread-note"],"media_list":[{"ref":"media%d"},{"ref":"unread-media"}]}`, i, i, i, i, i, i))
		fake.SeedJSON(t, "people", fmt.Sprintf(`{"handle":"child%d","primary_name":{"first_name":"Child %d"}}`, i, i))
		fake.SeedJSON(t, "events", fmt.Sprintf(`{"handle":"event%d","type":"Marriage"}`, i))
		fake.SeedJSON(t, "citations", fmt.Sprintf(`{"handle":"citation%d","source_handle":"unread-source"}`, i))
		fake.SeedJSON(t, "notes", fmt.Sprintf(`{"handle":"note%d","text":{"string":"Context"}}`, i))
		fake.SeedJSON(t, "media", fmt.Sprintf(`{"handle":"media%d","desc":"Image"}`, i))
	}
	result := executeImport(t, base, "families", "show", "handle:family2", "handle:family0", "handle:family1", "--sections", "children,events,evidence,notes,media", "--linked-limit", "1", "--evidence", "citations")
	for _, view := range resource.List(result["records"]) {
		for _, section := range []string{"children", "events", "evidence", "notes", "media"} {
			status := view.Obj("section_status").Obj(section)
			if status.Str("count") != "1" || status.Str("total") != "2" || status["complete"] != false {
				t.Fatal("per-root section bounds or totals lost", section, view)
			}
		}
		if resource.List(view.Obj("children")["records"])[0].Obj("reference").Str("future") != "9007199254740993" {
			t.Fatal("native reference metadata lost", view)
		}
	}
	assertResearchBatches(t, commandRequests(fake.Requests()), map[string]int{"families": 1, "people": 1, "events": 1, "citations": 1, "notes": 1, "media": 1})
}

func TestShowManyIncomingEvidenceRespectsEachRootsSelectedOwners(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "events", `{"handle":"a"}`)
	fake.SeedJSON(t, "events", `{"handle":"b"}`)
	fake.SeedJSON(t, "people", `{"handle":"first-b","primary_name":{"first_name":"Selected B"},"event_ref_list":[{"ref":"b","citation_list":["cb"]}]}`)
	fake.SeedJSON(t, "people", `{"handle":"selected-a","primary_name":{"first_name":"Selected A"},"event_ref_list":[{"ref":"a","citation_list":["ca"]},{"ref":"b","citation_list":["unread-citation"]}]}`)
	fake.SeedJSON(t, "citations", `{"handle":"ca"}`)
	fake.SeedJSON(t, "citations", `{"handle":"cb"}`)
	result := executeImport(t, base, "events", "show", "handle:a", "handle:b", "--sections", "participants,evidence", "--linked-limit", "1", "--evidence", "citations")
	views := resource.List(result["records"])
	for i, name := range []string{"Selected A", "Selected B"} {
		participants := resource.List(views[i].Obj("participants")["records"])
		if len(participants) != 1 || participants[0].Obj("owner").Str("name") != name || len(resource.List(resource.List(participants[0]["references"])[0]["evidence"])) != 1 {
			t.Fatal("selected incoming reference evidence lost", views[i])
		}
	}
	if views[1].Obj("participants").Str("total") != "2" || views[1]["sections_complete"] != false {
		t.Fatal("incoming boundary lost", views[1])
	}
	assertResearchBatches(t, commandRequests(fake.Requests()), map[string]int{"events": 1, "events backlinks": 1, "people": 1, "citations": 1})
}

func TestShowManyHierarchiesBatchEachDepthAndKeepUnreadBoundaries(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	for i := range 2 {
		fake.SeedJSON(t, "places", fmt.Sprintf(`{"handle":"root%d","title":"Town %d","placeref_list":[{"ref":"parent%d","future":9007199254740993}]}`, i, i, i))
		fake.SeedJSON(t, "places", fmt.Sprintf(`{"handle":"parent%d","title":"County %d","placeref_list":[{"ref":"unread-grandparent%d"}]}`, i, i, i))
	}
	result := executeImport(t, base, "places", "show", "handle:root1", "handle:root0", "handle:root1", "--sections", "hierarchy", "--hierarchy-depth", "1", "--linked-limit", "2")
	for _, view := range resource.List(result["records"]) {
		if view.Obj("hierarchy").Str("count") != "2" || view["sections_complete"] != false || len(resource.List(view.Obj("hierarchy")["links"])) != 2 {
			t.Fatal("per-root traversal or boundary changed", view)
		}
	}
	// Each depth reads its places in one batch, with backlinks only for the
	// roots, since parents are followed only upward; repeated roots and
	// rendering reuse them.
	assertResearchBatches(t, commandRequests(fake.Requests()), map[string]int{"places": 2, "places backlinks": 1})
}

func TestShowCompleteHierarchyKeepsAnEmptyBoundaryList(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "places", `{"handle":"root","title":"Town"}`)
	result := executeImport(t, base, "places", "show", "handle:root", "--sections", "hierarchy")
	boundary, ok := result.Obj("hierarchy")["boundary"].([]any)
	if !ok || len(boundary) != 0 {
		t.Fatal("complete hierarchy boundary must be an empty list", result)
	}
}

func TestShowManyMissingLinkedRecordProducesNoPartialOutput(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"first","event_ref_list":[{"ref":"present"}]}`)
	fake.SeedJSON(t, "people", `{"handle":"last","event_ref_list":[{"ref":"missing"}]}`)
	fake.SeedJSON(t, "events", `{"handle":"present"}`)
	if out, _, err := execute(t, "", append(base, "people", "show", "handle:first", "handle:last", "--sections", "events")...); err == nil || out != "" {
		t.Fatal("linked read failure produced partial output", out, err)
	}
}

func assertResearchBatches(t *testing.T, requests []grampsfake.Request, want map[string]int) {
	t.Helper()
	counts := map[string]int{}
	for _, request := range requests {
		if request.Method != "GET" || strings.Contains(request.Query.Encode(), "unread-") {
			t.Fatal("research fetched beyond a selected bound or wrote records", request)
		}
		if !request.Query.Has("handles") {
			t.Fatal("linked records or backlinks bypassed native handle batches", request)
		}
		if len(strings.Split(request.Query.Get("handles"), ",")) > 64 {
			t.Fatal("unbounded linked batch", request)
		}
		key := strings.Trim(strings.TrimPrefix(request.Path, "/api/"), "/")
		if request.Query.Get("backlinks") == "true" {
			key += " backlinks"
		}
		counts[key]++
	}
	if !maps.Equal(counts, want) {
		t.Fatal("selection was expanded one root at a time", counts, want)
	}
}
