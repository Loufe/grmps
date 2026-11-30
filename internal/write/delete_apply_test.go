package write

import (
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/testutil/writetest"
)

func deleteTransaction(action, class, handle string, before, after resource.Object) resource.Object {
	return resource.Object{"type": action, "_class": class, "handle": handle, "old": before, "new": after}
}

func TestDeletionTrustsItsNativeTransactionAndResolvesUnusableResponses(t *testing.T) {
	for _, mode := range []string{"success", "malformed related", "unknown class", "invalid handle", "wrong identity", "wrong action", "missing target", "malformed JSON", "empty receipt", "mixed scalar row", "lost unchanged"} {
		t.Run(mode, func(t *testing.T) {
			before := resource.Object{"_class": "Source", "handle": "s", "gramps_id": "S1", "title": "Original", "change": json.Number("1")}
			transactions := deletionTransactions(t, mode, before)
			fixture := &deletionServer{t: t, before: before, transactions: transactions, mode: mode}
			writer := writetest.Writer(t, fixture.ServeHTTP)
			client := writer.Client()
			deletion := Deletion(DeleteOptions{Kind: resource.Sources, Refs: []string{"handle:s"}})
			plan, err := deletion.Prepare(t.Context(), client)
			if err != nil {
				t.Fatal(err)
			}
			hash, err := plan.ReviewHash()
			if err != nil {
				t.Fatal(err)
			}
			runtime := NewRuntime(writer, filepath.Join(t.TempDir(), "write.lock"))
			result, err := deletion.Run(t.Context(), runtime, Review{Expect: hash, Required: true})
			if fixture.dispatches != 1 {
				t.Fatal("deletion was retried", fixture.dispatches, result, err)
			}
			switch mode {
			case "success":
				assertDeletionEffects(t, result, err, fixture.reads)
				if err != nil || result.Outcome.Outcome != "deleted" {
					t.Fatal("trusted deletion failed", result, err)
				}
			case "lost unchanged":
				var failure *OutcomeError
				if !errors.As(err, &failure) || failure.Result.Outcome != "uncertain" || fixture.reads != 1 {
					t.Fatal("lost deletion with target still visible was not reported uncertain", result, err, fixture.reads)
				}
			default:
				if err != nil || result.Outcome.Outcome != "deleted" || len(result.Outcome.Affected) != 1 || result.Outcome.Affected[0].Handle != "s" || *result.Outcome.DiffComplete || fixture.reads != 1 {
					t.Fatal("unusable deletion response was not resolved by reading its target", result, err, fixture.reads)
				}
			}
		})
	}
}

func mustEncode(t *testing.T, value any) []byte {
	t.Helper()
	data, err := resource.Encode(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func deletionTransactions(t *testing.T, mode string, before resource.Object) []resource.Object {
	t.Helper()
	person := resource.Object{"_class": "Person", "handle": "p", "gramps_id": "I1", "change": json.Number("1"), "citation_list": []any{"c"}, "future": json.Number("9007199254740993")}
	updated, _ := resource.Clone(person)
	updated["citation_list"], updated["change"] = []any{}, json.Number("2")
	final, _ := resource.Clone(updated)
	final["future"], final["change"] = json.Number("9007199254740995"), json.Number("3")
	citation := resource.Object{"_class": "Citation", "handle": "c", "gramps_id": "C1", "source_handle": "s"}
	transactions := []resource.Object{
		deleteTransaction("update", "Person", "p", person, updated),
		deleteTransaction("update", "Person", "p", updated, final),
		deleteTransaction("delete", "Citation", "c", citation, nil),
		deleteTransaction("delete", "Source", "s", before, nil),
	}
	switch mode {
	case "malformed related":
		delete(transactions[0], "old")
	case "unknown class":
		transactions = append(transactions, deleteTransaction("delete", "Unknown", "x", before, nil))
	case "invalid handle":
		transactions = append(transactions, deleteTransaction("delete", "Source", "../x", before, nil))
	case "wrong identity":
		transactions[0]["handle"] = "wrong"
	case "wrong action":
		transactions[0]["type"] = "delete"
	case "missing target":
		transactions = transactions[:3]
	}
	return transactions
}

type deletionServer struct {
	t            *testing.T
	before       resource.Object
	transactions []resource.Object
	mode         string
	deleted      bool
	dispatches   int
	reads        int
}

func (f *deletionServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Method + " " + r.URL.Path {
	case "GET /api/users/-/":
		testcheck.Check(f.t).Error(json.NewEncoder(w).Encode(resource.Object{"tree": "test-tree"}))
	case "GET /api/sources/":
		w.Header().Set("X-Total-Count", "1")
		testcheck.Check(f.t).Error(json.NewEncoder(w).Encode([]resource.Object{f.before}))
	case "DELETE /api/sources/s":
		f.deleted = f.mode != "lost unchanged"
		f.dispatches++
		switch f.mode {
		case "malformed JSON":
			testcheck.Check(f.t).Result(w.Write([]byte(`[{`)))
		case "empty receipt":
			testcheck.Check(f.t).Result(w.Write([]byte(`[]`)))
		case "mixed scalar row":
			testcheck.Check(f.t).Error(json.NewEncoder(w).Encode([]any{f.transactions[0], 42, f.transactions[1], f.transactions[2], f.transactions[3]}))
		case "lost unchanged":
			w.WriteHeader(500)
		default:
			testcheck.Check(f.t).Error(json.NewEncoder(w).Encode(f.transactions))
		}
	case "GET /api/sources/s":
		if f.deleted {
			f.reads++
			w.WriteHeader(404)
			return
		}
		current, _ := resource.Clone(f.before)
		if r.URL.Query().Has("backlinks") {
			current["backlinks"] = map[string]any{}
		} else if f.dispatches > 0 {
			f.reads++
		}
		testcheck.Check(f.t).Error(json.NewEncoder(w).Encode(current))
	default:
		f.t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(500)
	}
}

func assertDeletionEffects(t *testing.T, result Result, err error, reads int) {
	t.Helper()
	if len(result.Outcome.Affected) != 3 || len(result.Diff) != 3 || reads != 0 || !*result.Outcome.DiffComplete {
		t.Fatal("native transaction effects were read back or lost", result, err, reads)
	}
	if result.Outcome.Affected[0].Outcome != "updated" || result.Outcome.Affected[1].Outcome != "deleted" || !strings.Contains(string(mustEncode(t, result.Diff)), "9007199254740995") {
		t.Fatal("final aggregate or exact metadata lost", result)
	}
}
