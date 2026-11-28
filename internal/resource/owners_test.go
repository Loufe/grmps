package resource_test

import (
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func TestRecordOwnersBatchMatchesIndividualReadsInBoundedBatches(t *testing.T) {
	fake := grampsfake.New(t)
	fake.Seed(t, "sources", resource.Object{"handle": "register", "title": "Example register"})
	fake.Seed(t, "places", resource.Object{"handle": "town", "title": "Example town"})
	for i := range 70 {
		citation, event := fmt.Sprintf("citation-%d", i), fmt.Sprintf("event-%d", i)
		fake.Seed(t, "citations", resource.Object{"handle": citation, "source_handle": "register"})
		fake.Seed(t, "events", resource.Object{"handle": event, "type": "Birth", "place": "town", "citation_list": []any{citation}})
		fake.Seed(t, "people", resource.Object{"handle": fmt.Sprintf("person-%d", i), "event_ref_list": []any{map[string]any{"ref": event, "role": "Primary"}}})
	}
	targets := []resource.Reference{{Type: resource.Sources, Handle: "register"}, {Type: resource.Places, Handle: "town"}}
	for i := range 3 {
		targets = append(targets, resource.Reference{Type: resource.Events, Handle: fmt.Sprintf("event-%d", i)})
	}
	targets = append(targets, targets[0])
	start := len(fake.Requests())
	lookup := resource.NewLookup(fake.Client())
	batch, err := lookup.RecordOwnersBatch(t.Context(), targets, 2)
	if err != nil {
		t.Fatal(err)
	}
	requests := fake.Requests()[start:]
	// Three target types, then owners per level and type: 3 people; 70
	// citations and 67 further events with backlinks; 67 further people.
	if len(requests) != 10 {
		t.Fatal("owner reads were not batched by level and type", requestLog(requests))
	}
	for _, request := range requests {
		if request.Method != "GET" || !strings.HasSuffix(request.Path, "/") || len(strings.Split(request.Query.Get("handles"), ",")) > 64 {
			t.Fatal("owner read was not a bounded batch", request)
		}
	}
	if len(batch) != 5 || len(batch["sources/register"]) != 210 || len(batch["places/town"]) != 140 || len(batch["events/event-0"]) != 1 {
		t.Fatal("batched owners incomplete", len(batch), len(batch["sources/register"]), len(batch["places/town"]))
	}
	for _, target := range targets {
		individual, err := resource.NewLookup(fake.Client()).RecordOwnersBatch(t.Context(), []resource.Reference{target}, 2)
		if err != nil {
			t.Fatal(err)
		}
		key := target.Type.Name + "/" + target.Handle
		if !reflect.DeepEqual(individual[key], batch[key]) {
			t.Fatal("batched owners differ from an individual read", target)
		}
	}
	// Targets and traversed owners come from backlink reads; neither keeps
	// that metadata, and the targets need no further request.
	for _, owner := range batch["sources/register"][:3] {
		if _, leaked := owner.Obj("record")["backlinks"]; leaked {
			t.Fatal("backlink metadata leaked into owner records", owner)
		}
	}
	start = len(fake.Requests())
	for _, target := range targets {
		record, err := lookup.ByHandle(t.Context(), target.Type, target.Handle)
		if _, leaked := record["backlinks"]; err != nil || leaked {
			t.Fatal("target record not retained without backlinks", record, err)
		}
	}
	if len(fake.Requests()) != start {
		t.Fatal("target records read again")
	}
}

func TestRecordOwnersReportsABacklinkChangedDuringTheReadAsAConflict(t *testing.T) {
	fake := grampsfake.New(t)
	fake.Seed(t, "sources", resource.Object{"handle": "register", "title": "Example register"})
	fake.Seed(t, "citations", resource.Object{"handle": "moved", "source_handle": "other"})
	// The backlink was read before the citation moved to another source.
	fake.Override("GET /api/sources/{$}", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Total-Count", "1")
		if _, err := fmt.Fprint(w, `[{"handle":"register","title":"Example register","backlinks":{"citation":["moved"]}}]`); err != nil {
			t.Error(err)
		}
	})
	_, err := resource.NewLookup(fake.Client()).RecordOwnersBatch(t.Context(), []resource.Reference{{Type: resource.Sources, Handle: "register"}}, 0)
	var domain *fault.Error
	if !errors.As(err, &domain) || domain.Code != fault.ConflictCode || !strings.Contains(err.Error(), "no longer references") {
		t.Fatal("stale backlink was not a conflict", err)
	}
}

func requestLog(requests []grampsfake.Request) []string {
	log := []string{}
	for _, request := range requests {
		log = append(log, request.Method+" "+request.Path+"?"+request.Query.Encode())
	}
	return log
}
