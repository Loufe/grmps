package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestUndoInvalidOptionsFailBeforeHTTP(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	for _, args := range [][]string{
		{"history", "undo", "../42", "--dry-run"},
		{"history", "undo", "42", "--dry-run", "--max-wait", "0s"},
		{"history", "undo", "42", "--dry-run", "--poll-interval", "0s"},
	} {
		out, _, err := execute(t, "", append(base, args...)...)
		if err == nil || out != "" {
			t.Fatal("invalid undo emitted success", args, out, err)
		}
	}
	if requests := fake.Requests(); len(requests) > 0 {
		t.Fatal("invalid undo sent requests", requests)
	}
}

func TestHistoryListReportsNumericTotal(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	for i := range 3 {
		fake.Seed(t, "notes", resource.Object{"handle": fmt.Sprintf("n%d", i), "gramps_id": fmt.Sprintf("N%d", i)})
	}
	// The server logs reference-map updates as changes of class "7".
	fake.Override("GET /api/transactions/history/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		recorder := httptest.NewRecorder()
		next(recorder, r)
		var transactions []resource.Object
		testcheck.Check(t).Error(jsoninput.Decode(recorder.Body.Bytes(), &transactions))
		for _, transaction := range transactions {
			transaction["changes"] = append(transaction["changes"].([]any), map[string]any{"obj_class": "7", "trans_type": json.Number("0"), "obj_handle": "n0", "ref_handle": "t0", "old_data": map[string]any{}, "new_data": []any{"n0", "Note", "t0", "Tag"}})
		}
		w.Header().Set("X-Total-Count", recorder.Header().Get("X-Total-Count"))
		testcheck.Check(t).Error(json.NewEncoder(w).Encode(transactions))
	})
	out, _, err := execute(t, "", append(base, "history", "list", "--page-size", "2")...)
	if err != nil {
		t.Fatal(err)
	}
	var value resource.Object
	if err := jsoninput.Decode([]byte(out), &value); err != nil {
		t.Fatal(err)
	}
	records := resource.List(value["records"])
	if value["total"] != json.Number("3") || value["count"] != json.Number("2") || value["complete"] != false || value["next_page"] != json.Number("2") || len(records) != 2 || records[0].Str("id") != "3" || records[1].Str("id") != "2" {
		t.Fatal("history list lost collection metadata", out)
	}
	if changes := resource.List(records[0]["changes"]); len(changes) != 1 || changes[0].Str("obj_class") != "Note" {
		t.Fatal("history list kept a reference row", out)
	}
	if text, _, err := execute(t, "", append(base, "history", "list", "--format", "text")...); err != nil || strings.Contains(text, "added 7") || !strings.Contains(text, "added Note") {
		t.Fatal("history text counted a reference row", text, err)
	}
	if out, _, err = execute(t, "", append(base, "history", "list", "--result", "record", "--jq", "[.records[0].changes[].obj_class]")...); err != nil || out != "[\"Note\",\"7\"]\n" {
		t.Fatal("stored history lost its reference row", out, err)
	}
}

func TestObjectHistoryPreservesNativeJSON(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.Seed(t, "notes", resource.Object{"handle": "n1", "gramps_id": "N1"})
	const body = `[{"old_data":"<entry>","new_data":null,"id":9007199254740993}]`
	fake.Override("GET /api/transactions/history/objects/{class}/{handle}", func(w http.ResponseWriter, r *http.Request, _ http.HandlerFunc) {
		if r.URL.Path != "/api/transactions/history/objects/Note/n1" || r.URL.RawQuery != "new=true&old=true" {
			t.Errorf("object history request: %s", r.URL.RequestURI())
		}
		if _, err := fmt.Fprint(w, body); err != nil {
			t.Error(err)
		}
	})
	out, _, err := execute(t, "", append(base, "history", "object", "note:N1")...)
	if err != nil || out != body+"\n" {
		t.Fatal(out, err)
	}
}

func TestHistoryCommandTextViews(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "sources", `{"handle":"native-s1","gramps_id":"S1","title":"Old title"}`)
	_, _, err := execute(t, "", append(base, "sources", "edit", "S1", "--title", "New title")...)
	if err != nil {
		t.Fatal(err)
	}
	commandText(t, base, []string{"history", "list", "--page-size", "1"}, "Transaction", "updated Source", "incomplete", "--page 2")
	commandText(t, base, []string{"history", "get", fake.LatestTransaction()}, "Record changes (1)", "Source S1 updated", "Old title → New title")
	commandText(t, base, []string{"history", "object", "source:S1"}, "Record history (2)", "Source S1 added", "Source S1 updated")
}
