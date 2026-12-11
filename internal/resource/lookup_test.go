package resource_test

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestLookupReadsEachRecordOnce(t *testing.T) {
	server := grampsfake.New(t)
	server.SeedJSON(t, "citations", `{"handle":"c1","gramps_id":"C1"}`)
	lookup := resource.NewLookup(server.Client())
	citations := resource.Citations

	handles, err := lookup.Handles(context.Background(), citations, []string{"C1", "C1", "c1"})
	if err != nil || !slices.Equal(handles, []string{"c1"}) {
		t.Fatalf("handles = %v, %v", handles, err)
	}
	if reads := len(server.Requests()); reads != 2 {
		t.Fatalf("reads = %d, want 2: unqualified c1 must check for an ID before reusing its handle", reads)
	}

	record, _ := lookup.Find(context.Background(), citations, "C1")
	record["gramps_id"] = "changed"
	if again, _ := lookup.Find(context.Background(), citations, "C1"); again.Str("gramps_id") != "C1" {
		t.Fatal("changing a found record changed the cached copy")
	}

	if _, err := lookup.Handles(context.Background(), citations, []string{"C1", "C9"}); err == nil || !strings.Contains(err.Error(), `no citation with Gramps ID or handle "C9"`) {
		t.Fatalf("missing reference error = %v", err)
	}
	for _, ref := range []string{"C1", "citation:", "planet:P1"} {
		if _, _, err := lookup.Target(context.Background(), ref); err == nil || !strings.Contains(err.Error(), "must be TYPE:ID") {
			t.Fatalf("Target(%q) error = %v", ref, err)
		}
	}
	if kind, record, err := lookup.Target(context.Background(), "citation:C1"); err != nil || kind != resource.Citations || record.Str("handle") != "c1" {
		t.Fatalf("Target = %v, %v, %v", kind.Name, record, err)
	}
}

func TestLookupSeparatesIDsHandlesAndAliasesInEitherOrder(t *testing.T) {
	for _, shared := range []string{"shared", "abcdef1234567890abcdef1234567890", "$register"} {
		for _, handleFirst := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/handle-first=%t", shared, handleFirst), func(t *testing.T) {
				server := grampsfake.New(t)
				server.SeedJSON(t, "sources", fmt.Sprintf(`{"handle":%q,"gramps_id":"S1","title":"Handle owner"}`, shared))
				server.SeedJSON(t, "sources", fmt.Sprintf(`{"handle":"id-owner","gramps_id":%q,"title":"ID owner"}`, shared))
				lookup := resource.NewPlanningLookup(server.Client())
				kind := resource.Sources
				refs := []string{"id:" + shared, "handle:" + shared}
				if handleFirst {
					slices.Reverse(refs)
				}
				for _, ref := range refs {
					if _, err := lookup.Find(t.Context(), kind, ref); err != nil {
						t.Fatal(err)
					}
				}
				planned := resource.Object{"handle": "planned", "gramps_id": "SP", "title": "Planned owner"}
				if err := lookup.RememberAlias(kind, "$register", planned); err != nil {
					t.Fatal(err)
				}
				for ref, title := range map[string]string{"id:" + shared: "ID owner", "handle:" + shared: "Handle owner", "$register": "Planned owner", "id:S1": "Handle owner"} {
					record, err := lookup.Find(t.Context(), kind, ref)
					if err != nil || record.Str("title") != title {
						t.Fatal("namespace collision resolved the wrong record", ref, record, err)
					}
				}
				byHandle, err := lookup.ByHandle(t.Context(), kind, shared)
				if err != nil || byHandle.Str("title") != "Handle owner" {
					t.Fatal("known handle used an ID/alias entry", byHandle, err)
				}
				if shared == "shared" {
					bare, err := lookup.Find(t.Context(), kind, shared)
					if err != nil || bare.Str("title") != "ID owner" {
						t.Fatal("bare nonhexadecimal reference lost ID precedence", bare, err)
					}
				}
				originals, err := lookup.Originals()
				if err != nil || len(originals) != 2 {
					t.Fatal("planning lost distinct original records", originals, err)
				}
			})
		}
	}
}

func TestBorrowByHandleRejectsInvalidHandlesAndResponses(t *testing.T) {
	server := grampsfake.New(t)
	kind := resource.Sources
	lookup := resource.NewPlanningLookup(server.Client())
	if _, err := lookup.BorrowByHandle(t.Context(), kind, "one,two"); err == nil || !strings.Contains(err.Error(), "invalid source handle") || len(server.Requests()) != 0 {
		t.Fatal("invalid handle reached the server", err)
	}
	for _, test := range []struct{ body, message string }{
		{"null", "expected a JSON record"},
		{`{"handle":"other"}`, "native source returned a different handle"},
	} {
		server.Override("GET /api/sources/expected", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
			testcheck.Check(t).Result(fmt.Fprint(w, test.body))
		})
		record, err := lookup.BorrowByHandle(t.Context(), kind, "expected")
		if record != nil || err == nil || !strings.Contains(err.Error(), test.message) {
			t.Fatal("invalid native response was accepted", record, err)
		}
	}
	originals, err := lookup.Originals()
	if err != nil || len(originals) != 0 {
		t.Fatal("invalid native response was recorded", originals, err)
	}
}

func TestLookupBatchNeverMistakesCachedIDForRequestedHandle(t *testing.T) {
	server := grampsfake.New(t)
	server.SeedJSON(t, "sources", `{"handle":"id-owner","gramps_id":"shared","title":"By ID"}`)
	server.SeedJSON(t, "sources", `{"handle":"shared","gramps_id":"S1","title":"By handle"}`)
	lookup := resource.NewLookup(server.Client())
	kind := resource.Sources
	if _, err := lookup.Find(t.Context(), kind, "id:shared"); err != nil {
		t.Fatal(err)
	}
	if err := lookup.Batch(t.Context(), kind, []string{"shared"}); err != nil {
		t.Fatal(err)
	}
	record, err := lookup.ByHandle(t.Context(), kind, "shared")
	if err != nil || record.Str("title") != "By handle" || len(server.Requests()) != 2 {
		t.Fatal("batch skipped a handle because its string was cached as an ID", record, err, server.Requests())
	}
}

func TestExplicitIDNeverFallsBackToLiveOrPlannedHandle(t *testing.T) {
	for _, cached := range []bool{false, true} {
		t.Run(fmt.Sprint(cached), func(t *testing.T) {
			server := grampsfake.New(t)
			server.SeedJSON(t, "sources", `{"handle":"missing-id","gramps_id":"S1"}`)
			lookup := resource.NewLookup(server.Client())
			kind := resource.Sources
			if cached {
				if err := lookup.Batch(t.Context(), kind, []string{"missing-id"}); err != nil {
					t.Fatal(err)
				}
			}
			if err := lookup.Remember(kind, resource.Object{"handle": "planned-id"}); err != nil {
				t.Fatal(err)
			}
			for _, ref := range []string{"id:missing-id", "id:planned-id"} {
				if _, err := lookup.Find(t.Context(), kind, ref); err == nil || !resource.IsNotFound(err) {
					t.Fatal("strict ID used a handle", ref, err)
				}
				if _, err := resource.Get(t.Context(), server.Client(), kind, ref, nil); err == nil || !resource.IsNotFound(err) {
					t.Fatal("direct ID get used a handle", ref, err)
				}
			}
			for _, request := range server.Requests() {
				if request.Path != "/api/sources/" || !request.Query.Has("gramps_id") && !request.Query.Has("handles") {
					t.Fatal("strict ID issued a handle request", request)
				}
			}
		})
	}
}

func TestLookupAliasOverlaysKeepOriginalsAndStrictIdentifiersSeparate(t *testing.T) {
	server := grampsfake.New(t)
	server.SeedJSON(t, "sources", `{"handle":"shared","gramps_id":"S1","title":"Original"}`)
	server.SeedJSON(t, "sources", `{"handle":"other","gramps_id":"shared","title":"Other"}`)
	lookup := resource.NewPlanningLookup(server.Client())
	kind := resource.Sources
	planned, err := lookup.Find(t.Context(), kind, "handle:shared")
	if err != nil {
		t.Fatal(err)
	}
	planned["title"] = "Planned"
	if err := lookup.RememberAlias(kind, "$register", planned); err != nil {
		t.Fatal(err)
	}
	planned["title"] = "Updated overlay"
	if err := lookup.Remember(kind, planned); err != nil {
		t.Fatal(err)
	}
	planned["title"] = "Caller mutation"
	for _, ref := range []string{"$register", "id:S1", "handle:shared"} {
		current, err := lookup.Find(t.Context(), kind, ref)
		if err != nil || current.Str("title") != "Updated overlay" {
			t.Fatal("overlay alias failed or caller changed the cache", ref, current, err)
		}
	}
	other, err := lookup.Find(t.Context(), kind, "id:shared")
	if err != nil || other.Str("title") != "Other" {
		t.Fatal("overlay took another record's ID", other, err)
	}
	originals, err := lookup.Originals()
	if err != nil || len(originals) != 2 || originals[1].Record.Str("title") != "Original" {
		t.Fatal("overlay changed original guards", originals, err)
	}
	if err := lookup.RememberAlias(kind, "$register", other); err == nil {
		t.Fatal("alias could silently switch owners")
	}
}

func TestPlanningLookupKeepsOriginalsSeparateFromOverlays(t *testing.T) {
	server := grampsfake.New(t)
	server.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Original","future":9007199254740993}`)
	lookup := resource.NewPlanningLookup(server.Client())
	kind := resource.Sources
	planned, err := lookup.Find(context.Background(), kind, "S1")
	if err != nil {
		t.Fatal(err)
	}
	planned["title"] = "Planned"
	if err := lookup.RememberAlias(kind, "$register", planned); err != nil {
		t.Fatal(err)
	}
	originals, err := lookup.Originals()
	if err != nil || len(originals) != 1 || originals[0].Record.Str("title") != "Original" || originals[0].Record.Str("future") != "9007199254740993" {
		t.Fatal("planned overlay overwrote the guarded original", originals, err)
	}
	originals[0].Record["title"] = "Caller changed the copy"
	originals, err = lookup.Originals()
	if err != nil || originals[0].Record.Str("title") != "Original" {
		t.Fatal("caller modified the captured original", err)
	}
	for _, ref := range []string{"S1", "id:S1", "handle:s1", "$register"} {
		current, err := lookup.Find(context.Background(), kind, ref)
		if err != nil || current.Str("title") != "Planned" || len(server.Requests()) != 1 {
			t.Fatal("aliases did not share the planned overlay", current, err)
		}
	}
}

func TestLookupIndexesReplayPlannedTagsInEitherOrder(t *testing.T) {
	for _, indexFirst := range []bool{false, true} {
		t.Run(fmt.Sprint("index first=", indexFirst), func(t *testing.T) {
			server := grampsfake.New(t)
			server.SeedJSON(t, "tags", `{"handle":"t1","name":"Old"}`)
			lookup := resource.NewPlanningLookup(server.Client())
			tags := resource.Tags
			if indexFirst {
				if tag, err := lookup.TagByName(t.Context(), resource.TaskTag); err != nil || tag != nil {
					t.Fatal("unexpected native task tag", tag, err)
				}
			}
			renamed, err := lookup.Find(t.Context(), tags, "t1")
			if err != nil {
				t.Fatal(err)
			}
			renamed["name"] = "Renamed"
			for _, planned := range []resource.Object{renamed, {"handle": "t2", "name": resource.TaskTag}} {
				if err := lookup.Remember(tags, planned); err != nil {
					t.Fatal(err)
				}
			}
			for name, handle := range map[string]string{resource.TaskTag: "t2", "Renamed": "t1", "Old": ""} {
				tag, err := lookup.TagByName(t.Context(), name)
				if err != nil || tag.Str("handle") != handle {
					t.Fatal("tag index ignored planned overlays", name, tag, err)
				}
			}
			originals, err := lookup.Originals()
			if err != nil || len(originals) != 1 || originals[0].Record.Str("name") != "Old" {
				t.Fatal("planned tag became a guarded original", originals, err)
			}
		})
	}
}

func identityRecord(handle, familySearch string) resource.Object {
	attributes := []any{}
	if familySearch != "" {
		attributes = append(attributes, map[string]any{"type": "FamilySearch ID", "value": familySearch})
	}
	return resource.Object{"handle": handle, "gramps_id": strings.ToUpper(handle), "attribute_list": attributes}
}

func TestLookupIndexesReplayPlannedIdentityMovesInEitherOrder(t *testing.T) {
	for _, indexFirst := range []bool{false, true} {
		t.Run(fmt.Sprint("index first=", indexFirst), func(t *testing.T) {
			server := grampsfake.New(t)
			server.Seed(t, "people", identityRecord("a", "TEST-123"), identityRecord("b", ""), identityRecord("c", ""))
			lookup := resource.NewPlanningLookup(server.Client())
			people := resource.People
			moved := identityRecord("b", "TEST-123")
			if indexFirst {
				if err := lookup.CheckPersonExternalIdentities(t.Context(), identityRecord("b", ""), moved); err == nil || !strings.Contains(err.Error(), "already belongs to person a") {
					t.Fatal("identity owned by another person was accepted", err)
				}
			}
			// Person a was never read through this lookup; its native identity
			// comes only from the collection index.
			if err := lookup.Remember(people, identityRecord("a", "")); err != nil {
				t.Fatal(err)
			}
			if err := lookup.CheckPersonExternalIdentities(t.Context(), identityRecord("b", ""), moved); err != nil {
				t.Fatal("moving an identity between people was a false conflict", err)
			}
			if err := lookup.Remember(people, moved); err != nil {
				t.Fatal(err)
			}
			if err := lookup.CheckPersonExternalIdentities(t.Context(), identityRecord("c", ""), identityRecord("c", "TEST-123")); err == nil || !strings.Contains(err.Error(), "already belongs to person b") {
				t.Fatal("planned identity owner was not indexed", err)
			}
		})
	}
}

func TestParseSubjectChecksReferenceAndPath(t *testing.T) {
	for _, test := range []struct{ subject, kind, ref, path string }{
		{"person:I0001", "people", "I0001", ""},
		{"person:I0001/primary_name.citation_list", "people", "I0001", "primary_name.citation_list"},
		{"family:$planned/media_list", "families", "$planned", "media_list"},
	} {
		kind, ref, path, err := resource.ParseSubject(test.subject)
		if err != nil || kind.Name != test.kind || ref != test.ref || path != test.path {
			t.Fatalf("resource.ParseSubject(%q) = %s, %q, %q, %v", test.subject, kind.Name, ref, path, err)
		}
	}
	for _, subject := range []string{"", "person", "person:", "unknown:I1", "person:I0001/", "person:$", "person:id:", "person:..", "person:a\\b"} {
		if _, _, _, err := resource.ParseSubject(subject); err == nil {
			t.Fatalf("resource.ParseSubject(%q) accepted an invalid subject", subject)
		}
	}
	// Citation subjects check their reference like every other subject.
	if _, _, _, err := resource.CitationSubject("person:$"); err == nil {
		t.Fatal("CitationSubject accepted an empty planned reference")
	}
	if _, _, path, err := resource.CitationSubject("person:I0001"); err != nil || path != "citation_list" {
		t.Fatal(path, err)
	}
}
