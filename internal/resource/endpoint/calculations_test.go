package endpoint

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestNativeCalculationOptions(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/people/p":
			testcheck.Check(t).Result(fmt.Fprint(w, `{"handle":"p","gramps_id":"I1","change":1}`))
		case "/api/living/p/dates":
			if r.URL.Query().Get("max_age_probably_alive") != "100" || r.URL.Query().Get("locale") != "en" {
				t.Error("native estimate options changed", r.URL.Query())
			}
			testcheck.Check(t).Result(fmt.Fprint(w, `{"birth":"about 1900","death":"","explain":"related record","other":null,"future":9223372036854775807}`))
		case "/api/events/first", "/api/events/last":
			testcheck.Check(t).Result(fmt.Fprintf(w, `{"handle":%q}`, r.URL.Path[len("/api/events/"):]))
		case "/api/events/first/span/last":
			if r.URL.Query().Get("as_age") != "false" || r.URL.Query().Get("precision") != "3" {
				t.Error("span options lost", r.URL.Query())
			}
			testcheck.Check(t).Result(fmt.Fprint(w, `{"span":"","future":true}`))
		case "/api/facts/":
			if r.URL.Query().Get("handle") != "p" || r.URL.Query().Get("person") != "Ancestors" || r.URL.Query().Get("rank") != "2" {
				t.Error("statistics filter/anchor options lost", r.URL.Query())
			}
			testcheck.Check(t).Result(fmt.Fprint(w, `[{"key":"native","objects":[{"handle":"p","value":9223372036854775807}],"future":true}]`))
		default:
			t.Error("unexpected calculation request", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	client, _, _ := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "opaque"}}})
	options := resource.Object{"max_age_probably_alive": json.Number("100"), "locale": "en"}
	result, native, err := NativeCalculation(t.Context(), client, "estimated-dates", []string{"handle:p"}, options)
	if err != nil || !result.Estimate || native.Str("future") != "9223372036854775807" || native.Str("death") != "" {
		t.Fatal("estimates or native fields changed", result, err)
	}
	span, _, err := NativeCalculation(t.Context(), client, "span", []string{"handle:first", "handle:last"}, resource.Object{"as_age": false, "precision": json.Number("3")})
	if err != nil || span.From.Str("handle") != "first" || span.Result.Str("span") != "" {
		t.Fatal("empty native span or event order changed", span, err)
	}
	statistics, facts, err := NativeFacts(t.Context(), client, "handle:p", resource.Object{"person": "Ancestors", "rank": 2})
	if err != nil || statistics.Anchor.Str("handle") != "p" || len(facts) != 1 || resource.List(facts[0]["objects"])[0].Str("value") != "9223372036854775807" {
		t.Fatal("statistics precision or anchor lost", statistics, err)
	}
	for _, options := range []resource.Object{{"person": "Ancestors"}, {"handle": "p"}} {
		if _, _, err := NativeFacts(t.Context(), client, "", options); err == nil {
			t.Fatal("unbound statistics filter accepted", options)
		}
	}
}
