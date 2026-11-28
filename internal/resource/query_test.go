package resource

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestStructuredQueryPaginationAndContinuation(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Method != "POST" || r.URL.Path != "/api/people/query/" {
			t.Errorf("wrong query request %s %s", r.Method, r.URL.Path)
		}
		var q StructuredQuery
		body, _ := io.ReadAll(r.Body)
		if err := jsoninput.Decode(body, &q); err != nil {
			t.Error(err)
			return
		}
		if len(q.Select) != 2 || q.Select[1] != "count(events) as events" || !q.Count {
			t.Error("query selections/count changed", q)
		}
		start := 0
		switch q.After {
		case "h1":
			start = 1
		case "h2":
			start = 2
		}
		end := min(start+q.Limit, 3)
		w.Header().Set("X-Total-Count", "3")
		items := []Object{}
		for i := start; i < end; i++ {
			items = append(items, Object{"handle": fmt.Sprintf("h%d", i+1), "events": i})
		}
		var cursor any
		if end < 3 {
			cursor = fmt.Sprintf("h%d", end)
		}
		responseBody, _ := Encode(Object{"items": items, "next_after": cursor})
		testcheck.Check(t).Result(w.Write(responseBody))
	}))
	defer server.Close()
	client, _, _ := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", Tokens: gramps.Tokens{Access: "test-token"}})
	query := StructuredQuery{Select: []any{"handle", "count(events) as events"}, Limit: 2, Count: true}
	first, err := QueryRecords(t.Context(), client, People, query, true, 2)
	if err != nil || first.Complete || first.Exhausted || first.Count != 2 || *first.NextAfter != "h2" || *first.Total != 3 {
		t.Fatal("capped query lost continuation", first, err)
	}
	query.After = *first.NextAfter
	tail, err := QueryRecords(t.Context(), client, People, query, true, 0)
	if err != nil || tail.Complete || !tail.Exhausted || tail.Count != 1 || tail.StartAfter != "h2" {
		t.Fatal("cursor suffix incorrectly claims completeness", tail, err)
	}
	query.After = ""
	whole, err := QueryRecords(t.Context(), client, People, query, true, 0)
	if err != nil || !whole.Complete || whole.Count != 3 || whole.Pages != 2 {
		t.Fatal("whole query incomplete", whole, err)
	}
	one, err := QueryRecords(t.Context(), client, People, query, false, 1)
	if err != nil || one.Count != 1 || *one.NextAfter != "h1" {
		t.Fatal("limit skipped records", one, err)
	}
	if requests != 5 {
		t.Fatal("unexpected request count", requests)
	}
}

func TestStructuredQueryRejectsChangingAndMalformedResponses(t *testing.T) {
	for _, tc := range []struct {
		name      string
		responses []string
		totals    []string
		conflict  bool
	}{
		{"changing total", []string{`{"items":[{"handle":"h1"}],"next_after":"h1"}`, `{"items":[{"handle":"h2"}],"next_after":null}`}, []string{"2", "3"}, true},
		{"repeated cursor", []string{`{"items":[{"handle":"h1"}],"next_after":"h1"}`, `{"items":[{"handle":"h1"}],"next_after":"h1"}`}, []string{"2", "2"}, true},
		{"inconsistent total", []string{`{"items":[{"handle":"h1"}],"next_after":null}`}, []string{"2"}, true},
		{"missing count", []string{`{"items":[],"next_after":null}`}, []string{""}, false},
		{"missing cursor", []string{`{"items":[]}`}, []string{"0"}, false},
		{"missing items", []string{`{"next_after":null}`}, []string{"0"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if n >= len(tc.responses) {
					t.Error("unexpected extra page")
					w.WriteHeader(500)
					return
				}
				w.Header().Set("X-Total-Count", tc.totals[n])
				testcheck.Check(t).Result(fmt.Fprint(w, tc.responses[n]))
				n++
			}))
			defer server.Close()
			client, _, _ := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", Tokens: gramps.Tokens{Access: "test-token"}})
			_, err := QueryRecords(t.Context(), client, People, StructuredQuery{Limit: 1, Count: true}, true, 0)
			var domain *fault.Error
			if err == nil || tc.conflict != (errors.As(err, &domain) && domain.Code == fault.ConflictCode) {
				t.Fatal("unsafe query accepted or misclassified", err)
			}
		})
	}
}

func TestStructuredQueryInputValidationAndExactNumbers(t *testing.T) {
	query, err := DecodeQuery([]byte(`{"select":[{"json_path":["birth","place","title"],"as":"birthplace"},"count(events) as events"],"where":[{"or":[{"column":"gender","op":"eq","value":1},{"exists":{"relationship":"notes","where":[{"column":"change","op":"gte","value":9007199254740993}]}}]}],"order_by":[{"column":"surname","direction":"asc"}]}`))
	if err != nil || query.Validate() != nil {
		t.Fatal(query, err, query.Validate())
	}
	body, _ := Encode(query)
	if !strings.Contains(string(body), "9007199254740993") || query.Limit != 50 || !query.Count {
		t.Fatal("query lost exact literals or defaults", string(body))
	}
	for _, body := range []string{`null`, `[]`, `{"unknown":true}`, `{"limit":null}`, `{"where":null}`, `{} {}`} {
		if _, err := DecodeQuery([]byte(body)); !isInvalidInput(err) {
			t.Fatal("undecodable query accepted", body, err)
		}
	}
	// The server checks the condition grammar with a 422.
	for _, body := range []string{`{"limit":0}`, `{"where":[{"column":"handle","op":"in","value":"h"}]}`, `{"where":[{"not":null}]}`} {
		if q, err := DecodeQuery([]byte(body)); err != nil || q.Validate() != nil {
			t.Fatal("query grammar checked locally", body, err)
		}
	}
}

func TestStructuredQueryBoundsConditionNesting(t *testing.T) {
	nested := func(depth int) StructuredQuery {
		condition := Object{"column": "handle", "op": "eq", "value": "h"}
		for i := range depth {
			switch i % 3 {
			case 0:
				condition = Object{"not": map[string]any(condition)}
			case 1:
				condition = Object{"or": []any{map[string]any(condition)}}
			default:
				condition = Object{"exists": map[string]any{"relationship": "notes", "where": []any{map[string]any(condition)}}}
			}
		}
		return StructuredQuery{Limit: 1, Where: []Object{condition}}
	}
	if err := nested(100).Validate(); err != nil {
		t.Fatal("100 nesting levels rejected", err)
	}
	if err := nested(101).Validate(); !isInvalidInput(err) || !strings.Contains(err.Error(), "100 nesting levels") {
		t.Fatal("unbounded condition nesting accepted", err)
	}
}
