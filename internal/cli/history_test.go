package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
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
