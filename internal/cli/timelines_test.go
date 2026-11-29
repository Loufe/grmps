package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestPlaceAndOwnTimelineFiltersHierarchyAndLimits(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "places", `{"handle":"town","gramps_id":"P1","title":"Town","placeref_list":[{"ref":"child"}]}`)
	fake.SeedJSON(t, "places", `{"handle":"child","gramps_id":"P2","title":"District","placeref_list":[{"ref":"town"}]}`)
	fake.SeedJSON(t, "people", `{"handle":"person","gramps_id":"I1","primary_name":{"first_name":"Research"},"event_ref_list":[{"ref":"birth","role":"Witness","unknown":9007199254740993},{"ref":"census","role":"Primary"},{"ref":"travel","role":"Primary"}]}`)
	for _, record := range []string{
		`{"handle":"birth","gramps_id":"E1","type":"Birth","place":"town","date":{"dateval":[0,0,1880,false]},"description":"Birth"}`,
		`{"handle":"census","gramps_id":"E2","type":"Census","place":"child","date":{"dateval":[0,0,1880,false]},"description":"Census"}`,
		`{"handle":"travel","gramps_id":"E3","type":"Naturalization","place":"child","date":{"dateval":[0,0,1900,false]},"description":"Travel"}`,
	} {
		fake.SeedJSON(t, "events", record)
	}
	start := len(fake.Requests())
	result := executeImport(t, base, "places", "timeline", "P1", "--descendants", "--event-classes", "residence,travel", "--evidence", "none")
	if result.Str("count") != "2" || result["complete"] != true || result.Str("places_read") != "2" {
		t.Fatal("hierarchy cycle/category union changed", result)
	}
	result = executeImport(t, base, "places", "timeline", "P1", "--descendants", "--max-places", "1")
	if result["complete"] != false || result["scope_complete"] != false || result.Str("count") != "1" {
		t.Fatal("place bound presented as complete", result)
	}
	result = executeImport(t, base, "places", "timeline", "P1", "--descendants", "--limit", "1")
	if result["complete"] != false || result.Str("total") != "3" {
		t.Fatal("limit lost scope", result)
	}
	result = executeImport(t, base, "people", "timeline", "I1", "--event-classes", "residence", "--dates", "1880/6/1-1880/6/30", "--evidence", "none")
	if result.Str("count") != "1" || resource.List(result["records"])[0].Str("gramps_id") != "E2" {
		t.Fatal("partial-date/own category filter changed", result)
	}
	for args, want := range map[string]string{
		"people timeline I1":               "E1 Birth, 1880, Birth, P1 Town (category vital)\n  contexts: I1 person (role Witness, unknown 9007199254740993)\n1 of 3 records, incomplete\ninclude families: true\nperson:           I1 Research\n",
		"places timeline P1 --descendants": "E1 Birth, 1880, Birth, P1 Town (category vital)\n  contexts: P1 Town, place\n1 of 3 records, incomplete\nboundary:            none\n",
	} {
		text, _, err := execute(t, "", append(append(slices.Clone(base), strings.Fields(args)...), "--evidence", "none", "--limit", "1", "--format", "text")...)
		if err != nil || !strings.HasPrefix(text, want) {
			t.Fatalf("%s text does not list the events, then their count, then the subject: %v\n%s", args, err, text)
		}
	}
	if len(mutations(fake.Requests()[start:])) != 0 {
		t.Fatal("timeline wrote records")
	}
}

func TestNativeTimelineExactCategoryUnionPaginationAndProfiles(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", "token")
	var pages []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveServerVersion(t, w, r) {
			return
		}
		if r.Method != "GET" {
			t.Errorf("timeline wrote %s", r.Method)
		}
		switch r.URL.Path {
		case "/api/families/":
			testcheck.Check(t).Result(fmt.Fprint(w, `[{"handle":"family","gramps_id":"F1"}]`))
		case "/api/families/family/timeline":
			if r.URL.Query().Has("events") || r.URL.Query().Has("event_classes") {
				t.Error("category union forwarded to lossy native type filter", r.URL.Query())
			}
			page := r.URL.Query().Get("page")
			pages = append(pages, page)
			w.Header().Set("X-Total-Count", "4")
			switch page {
			case "1":
				testcheck.Check(t).Result(fmt.Fprint(w, `[{"handle":"birth","type":"Birth","age":"1","date":"1880"},{"handle":"marriage","type":"Marriage License","date":"1890","future":9007199254740993}]`))
			case "2":
				testcheck.Check(t).Result(fmt.Fprint(w, `[{"handle":"travel","type":"Naturalization","date":"1900","person":{"relationship":"father"}}]`))
			case "3":
				testcheck.Check(t).Result(fmt.Fprint(w, `[{"handle":"divorce","type":"Divorce","date":"1910"}]`))
			default:
				t.Error("timeline read past the reported total", page)
				w.WriteHeader(500)
			}
		case "/api/events/":
			if r.URL.Query().Get("handles") != "marriage,travel,divorce" {
				t.Error("unselected native dates fetched", r.URL.Query())
			}
			w.Header().Set("X-Total-Count", "3")
			testcheck.Check(t).Result(fmt.Fprint(w, `[{"handle":"divorce","type":"Divorce","date":{"dateval":[0,0,1910,false]}},{"handle":"marriage","type":"Marriage License","date":{"dateval":[0,0,1890,false]}},{"handle":"travel","type":"Naturalization","date":{"dateval":[0,0,1900,false]}}]`))
		default:
			t.Error("unexpected timeline request", r.URL.Path)
			w.WriteHeader(500)
		}
	}))
	defer server.Close()
	result := executeImport(t, []string{"--url", server.URL}, "families", "timeline", "F1", "--event-classes", "family,travel", "--native-dates")
	events := resource.List(result["records"])
	handles := []string{}
	for _, event := range events {
		handles = append(handles, event.Str("handle"))
	}
	if !slices.Equal(pages, []string{"1", "2", "3"}) || !slices.Equal(handles, []string{"marriage", "travel", "divorce"}) {
		t.Fatal("native timeline pages not read completely and in order", pages, handles)
	}
	if result["complete"] != true || result.Str("count") != "3" || result.Str("native_total") != "4" || events[0].Str("future") != "9007199254740993" || events[1].Obj("person").Str("relationship") != "father" || events[0].Obj("date_native") == nil {
		t.Fatal("native profile, dates or exact selection lost", result)
	}
	if plain := executeImport(t, []string{"--url", server.URL}, "families", "timeline", "F1", "--event-classes", "family,travel"); resource.List(plain["records"])[0]["date_native"] != nil {
		t.Fatal("native dates shown without --native-dates", plain)
	}
	text, _, err := execute(t, "", "--url", server.URL, "families", "timeline", "F1", "--event-classes", "family,travel", "--format", "text")
	if want := "Marriage License, 1890 (category family, future 9007199254740993)\nNaturalization, 1900, father (category travel)\nDivorce, 1910 (category family)\n3 records\nanchor:       F1\n"; err != nil || !strings.HasPrefix(text, want) {
		t.Fatalf("native timeline text does not list the events, then their count, then the anchor: %v\n%s", err, text)
	}
	for _, flags := range [][]string{{"--event-classes", "invented"}, {"--dates", "1880/2/31-"}} {
		_, _, err := execute(t, "", append([]string{"--url", server.URL, "people", "relative-timeline", "I1"}, flags...)...)
		if err == nil {
			t.Fatal("invalid native option accepted", flags)
		}
	}
}

func TestPlaceTimelineBatchesBacklinksPerLevel(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "places", `{"handle":"town","gramps_id":"P1","title":"Town"}`)
	for i := range 3 {
		fake.SeedJSON(t, "places", fmt.Sprintf(`{"handle":"district%d","gramps_id":"P%d","title":"District %d","placeref_list":[{"ref":"town"}]}`, i, i+2, i))
		fake.SeedJSON(t, "events", fmt.Sprintf(`{"handle":"event%d","gramps_id":"E%d","type":"Census","place":"district%d","description":"Census %d"}`, i, i, i, i))
	}
	start := len(fake.Requests())
	result := executeImport(t, base, "places", "timeline", "P1", "--descendants", "--evidence", "none")
	if result.Str("count") != "3" || result.Str("places_read") != "4" || result["complete"] != true {
		t.Fatal("descendant timeline changed", result)
	}
	batches := 0
	for _, request := range fake.Requests()[start:] {
		if request.Query.Get("backlinks") != "true" {
			continue
		}
		if !request.Query.Has("handles") {
			t.Fatal("place backlinks were read one at a time", request)
		}
		batches++
	}
	if batches != 2 {
		t.Fatal("each hierarchy level should share one backlink batch", batches)
	}
}
