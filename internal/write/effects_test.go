package write

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/testutil/writetest"
)

func TestTypedWriteTrustsItsTransactionAndResolvesUnusableResponsesByReadingTheTarget(t *testing.T) {
	resolved := []string{"mixed scalar", "invalid related", "missing target", "missing target new", "lost response"}
	for _, scenario := range append([]string{"complete", "repeated record", "net no-op", "lost unchanged", "lost conflict"}, resolved...) {
		t.Run(scenario, func(t *testing.T) {
			eventKind, personKind := resource.Events, resource.People
			before := resource.Object{"handle": "e", "gramps_id": "E1", "change": json.Number("1"), "type": "Birth", "description": "evidence"}
			after, _ := resource.Clone(before)
			after["type"], after["change"] = "Residence", json.Number("2")
			peopleBefore := []resource.Object{
				{"handle": "p1", "gramps_id": "I1", "change": json.Number("1"), "birth_ref_index": json.Number("0"), "future": json.Number("9007199254740993")},
				{"handle": "p2", "gramps_id": "I2", "change": json.Number("1"), "birth_ref_index": json.Number("0"), "future": "keep"},
			}
			peopleAfter := []resource.Object{}
			for _, person := range peopleBefore {
				copy, _ := resource.Clone(person)
				copy["birth_ref_index"], copy["change"] = json.Number("-1"), json.Number("2")
				peopleAfter = append(peopleAfter, copy)
			}
			rows := []any{grampsfake.Transaction(eventKind, before, after), grampsfake.Transaction(personKind, peopleBefore[0], peopleAfter[0]), grampsfake.Transaction(personKind, peopleBefore[1], peopleAfter[1])}
			switch scenario {
			case "mixed scalar":
				rows = append(rows[:1], append([]any{json.Number("42")}, rows[1:]...)...)
			case "invalid related":
				rows[1] = resource.Object{"_class": "Person", "handle": "p1", "type": "update", "old": grampsfake.NativeState(personKind, peopleBefore[0]), "new": map[string]any{"_class": "Person", "handle": "p2", "gramps_id": "I1"}}
			case "missing target":
				rows = rows[1:]
			case "missing target new":
				rows[0] = resource.Object{"_class": "Event", "handle": "e", "type": "update", "old": grampsfake.NativeState(eventKind, before)}
			case "net no-op":
				temporary := resource.Object{"handle": "tmp", "gramps_id": "N9", "change": json.Number("2"), "text": map[string]any{"string": "temp", "tags": []any{}}}
				noteKind := resource.Notes
				rows = append(rows, grampsfake.Transaction(noteKind, nil, temporary), grampsfake.Transaction(noteKind, temporary, nil))
			case "repeated record":
				middle, _ := resource.Clone(peopleAfter[0])
				middle["change"] = json.Number("3")
				middle["note_list"] = []any{"n"}
				rows = append(rows, grampsfake.Transaction(personKind, peopleAfter[0], middle))
				peopleAfter[0] = middle
			}
			lost := scenario == "lost response" || scenario == "lost unchanged" || scenario == "lost conflict"
			stored := after
			switch scenario {
			case "lost unchanged":
				stored = before
			case "lost conflict":
				stored, _ = resource.Clone(after)
				stored["type"] = "Death"
			}
			fixture := &typedWriteServer{t: t, before: before, stored: stored, rows: rows, lost: lost}
			writer := writetest.Writer(t, fixture.ServeHTTP)
			execution, err := testSession(t, writer).Execute(context.Background(), []Step{{Type: eventKind, Before: before, After: after}})
			var failure *OutcomeError
			switch scenario {
			case "lost unchanged":
				if !errors.As(err, &failure) || failure.Result.Outcome != "uncertain" || !MayHaveCommitted(err) || fixture.writes != 1 {
					t.Fatalf("lost write with original state still visible was not reported uncertain: %+v %v", execution, err)
				}
				return
			case "lost conflict":
				if !errors.As(err, &failure) || failure.Result.Outcome != "uncertain" || len(execution.Records) != 0 || fixture.writes != 1 {
					t.Fatalf("conflicting state was not reported uncertain: %+v %v", execution, err)
				}
				return
			}
			if err != nil || fixture.writes != 1 || len(execution.Records) != 1 || !execution.Outcome.Verified {
				t.Fatalf("stored write not reported or replayed: %+v, %v, writes %d", execution, err, fixture.writes)
			}
			assertTypedWriteEffects(t, execution, fixture.reads, scenario, !slices.Contains(resolved, scenario))
		})
	}
}

func TestTransactionEffectsKeepFirstOldAndLastNewState(t *testing.T) {
	kind := resource.Sources
	before := resource.Object{"handle": "s", "gramps_id": "S1", "title": "Self-reference", "note_list": []any{"n"}}
	updated, _ := resource.Clone(before)
	updated["note_list"] = []any{}
	body, _ := resource.Encode([]resource.Object{grampsfake.Transaction(kind, before, updated), grampsfake.Transaction(kind, updated, nil)})
	effects, err := TransactionEffects(body)
	if err != nil || len(effects) != 1 || effects[0].After != nil || len(effects[0].Before["note_list"].([]any)) != 1 {
		t.Fatal("intermediate state used as final state or original", effects, err)
	}
	for _, body := range []string{`[]`, `{}`, `[{"_class":"Source","type":"add","new":{"_class":"Source","handle":"s"}}]`} {
		if _, err := TransactionEffects([]byte(body)); err == nil {
			t.Fatal("malformed transaction accepted", body)
		}
	}
}

func TestLaterMalformedMutationKeepsEarlierStoredDiff(t *testing.T) {
	for _, scenario := range []string{"malformed row", "lost response"} {
		t.Run(scenario, func(t *testing.T) {
			kind := resource.Events
			before := resource.Object{"handle": "e", "gramps_id": "E1", "change": json.Number("1"), "type": "Residence", "description": "original"}
			first, _ := resource.Clone(before)
			first["description"], first["change"] = "first", json.Number("2")
			second, _ := resource.Clone(first)
			second["description"], second["change"] = "second", json.Number("3")
			foreign, _ := resource.Clone(second)
			foreign["description"] = "foreign"
			current := before
			writes := 0
			writer := writetest.Writer(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "PUT" {
					writes++
					if writes == 1 {
						current = first
						testcheck.Check(t).Error(json.NewEncoder(w).Encode([]resource.Object{grampsfake.Transaction(kind, before, first)}))
					} else {
						current = foreign
						if scenario == "lost response" {
							w.WriteHeader(500)
						} else {
							testcheck.Check(t).Error(json.NewEncoder(w).Encode([]resource.Object{{"_class": "Event", "handle": "e", "type": "update", "old": grampsfake.NativeState(kind, first), "new": nil}}))
						}
					}
					return
				}
				testcheck.Check(t).Error(json.NewEncoder(w).Encode(current))
			})
			execution, err := testSession(t, writer).Execute(context.Background(), []Step{{Type: kind, Before: before, After: first}, {Type: kind, Before: first, After: second}})
			if err == nil || writes != 2 || len(execution.Records) != 1 || len(execution.Outcome.Affected) != 1 || execution.Outcome.Affected[0].Verified || execution.Outcome.Outcome != "uncertain" || len(execution.Diff) != 1 || !execution.Diff[0].Uncertain {
				t.Fatalf("prior stored state lost %+v %v", execution, err)
			}
			if *execution.Outcome.DiffComplete {
				t.Fatalf("unknown second state claimed complete %+v", execution)
			}
		})
	}
}

type typedWriteServer struct {
	t              *testing.T
	before, stored resource.Object
	rows           []any
	lost           bool
	writes, reads  int
}

func (f *typedWriteServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == "PUT":
		f.writes++
		if f.lost {
			w.WriteHeader(500)
			testcheck.Check(f.t).Result(fmt.Fprint(w, `{"message":"lost committed response"}`))
		} else {
			testcheck.Check(f.t).Error(json.NewEncoder(w).Encode(f.rows))
		}
	case r.URL.Path == "/api/events/e":
		f.reads++
		if f.writes == 0 {
			testcheck.Check(f.t).Error(json.NewEncoder(w).Encode(f.before))
		} else {
			testcheck.Check(f.t).Error(json.NewEncoder(w).Encode(f.stored))
		}
	default:
		f.t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(500)
	}
}

func assertTypedWriteEffects(t *testing.T, execution Execution, reads int, scenario string, complete bool) {
	t.Helper()
	if *execution.Outcome.DiffComplete != complete {
		t.Fatalf("wrong completeness: %+v", execution.Outcome)
	}
	if complete {
		affected := 3
		if scenario == "net no-op" {
			affected = 4
			if execution.Outcome.Affected[3].Outcome != "unchanged" {
				t.Fatal("net no-op native effect was reported as a change", execution)
			}
		}
		if reads != 1 || len(execution.Outcome.Affected) != affected || len(execution.Diff) != 3 || execution.Records[0].Str("_class") != "Event" {
			t.Fatalf("trusted transaction was read back or lost effects %+v (reads %d)", execution, reads)
		}
	} else if reads != 2 || len(execution.Outcome.Affected) != 1 || execution.Records[0].Str("type") != "Residence" {
		t.Fatalf("unusable response was not resolved by one target read %+v (reads %d)", execution, reads)
	}
	for _, diff := range execution.Diff {
		if diff.Handle == "p1" {
			for _, change := range diff.Changes {
				if change.Str("field") == "future" {
					t.Fatal("exact unknown number altered", change)
				}
			}
		}
	}
}
