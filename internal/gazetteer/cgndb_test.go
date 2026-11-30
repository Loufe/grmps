package gazetteer

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

const exampleName = `{"id":"ABCDE","name":"Example Falls","status":{"code":"previouslyOfficial"},"concise":{"code":"TOWN"},"province":{"code":"35"},"location":null,"latitude":45.1234567890123456789,"longitude":-80.5,"decision":"1901-02-03","future":true}`

func TestCGNDBSearchReturnsNameCandidatesWithExactCoordinates(t *testing.T) {
	var query string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("User-Agent"); got != "grmps/v1.2.3-test" {
			t.Errorf("User-Agent = %q; want supplied version", got)
		}
		if r.URL.Path != "/geonames.json" {
			http.NotFound(w, r)
			return
		}
		query = r.URL.RawQuery
		testcheck.Check(t).Result(w.Write([]byte(`{"items":[` + exampleName + `,{"id":"FGHIJ","name":"Example Falls","status":{"code":"official"},"concise":{"code":"FALL"},"province":{"code":"35"},"location":"Example County","latitude":45.2,"longitude":-80.6}]}`)))
	}))
	defer server.Close()
	client := CGNDB{BaseURL: server.URL, Version: "v1.2.3-test", HTTP: server.Client()}
	result, err := client.Search(context.Background(), SearchOptions{Query: "Example Falls", Province: "on", Type: "town", Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if query != "concise=TOWN&num=2&province=35&q=Example+Falls" {
		t.Fatal("unexpected query", query)
	}
	data, _ := json.Marshal(result)
	for _, want := range []string{`"latitude":45.1234567890123456789`, `"historical":true`, `"province":"ON","province_name":"Ontario"}`, `"url":"` + server.URL + `/geonames/ABCDE.html"`, `"location":"Example County"`, `"complete":false`} {
		if !strings.Contains(string(data), want) {
			t.Fatal("search result lacks", want, string(data))
		}
	}
	if _, err := client.Search(context.Background(), SearchOptions{Query: "Example", Province: "Atlantis", Limit: 2}); err == nil {
		t.Fatal("unknown province accepted")
	}
}

func TestCGNDBFeatureRequiresTheSelectedIDAndBoundedResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/geonames/ABCDE.json":
			testcheck.Check(t).Result(w.Write([]byte(exampleName)))
		case "/geonames/OTHER.json":
			testcheck.Check(t).Result(w.Write([]byte(`{"id":"ABCDE"}`)))
		case "/geonames/LARGE.json":
			testcheck.Check(t).Result(w.Write([]byte(`{"id":"LARGE","name":"` + strings.Repeat("x", maxResponseBytes) + `"}`)))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := CGNDB{BaseURL: server.URL, HTTP: server.Client()}
	feature, err := client.Feature(context.Background(), "ABCDE")
	if err != nil || feature.Latitude != "45.1234567890123456789" || feature.Label() != "CGNDB ABCDE: Example Falls (TOWN, ON; previouslyOfficial)" {
		t.Fatal(feature, err)
	}
	for _, id := range []string{"OTHER", "LARGE", "MISSING", "../x"} {
		if _, err := client.Feature(context.Background(), id); err == nil {
			t.Fatal("accepted feature", id)
		}
	}
}
