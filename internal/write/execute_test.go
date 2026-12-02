package write

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/testutil/writetest"
)

func TestUpdateStopsOnInterveningChangesEvenWithinSameTimestamp(t *testing.T) {
	for field, label := range map[string]string{"change": "Last changed", "future": "future", "new_field": "new field"} {
		t.Run(field, func(t *testing.T) {
			before := resource.Object{"handle": "p1", "gramps_id": "I1", "change": json.Number("7"), "note_list": []string{"old"}, "future": "original"}
			after, _ := resource.Clone(before)
			after["note_list"] = []string{"old", "new"}
			current, _ := resource.Clone(before)
			current[field] = "another edit"
			if field == "change" {
				current[field] = json.Number("8")
			}
			writes := 0
			writer := writetest.Writer(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					writes++
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				testcheck.Check(t).Error(json.NewEncoder(w).Encode(current))
			})
			_, err := testSession(t, writer).Execute(context.Background(), []Step{{Type: resource.People, Before: before, After: after}})
			if err == nil || !strings.Contains(err.Error(), "(field "+label+")") || !strings.Contains(err.Error(), "this write was not sent") || writes != 0 {
				t.Fatalf("overwrote an intervening change: %v, writes=%d", err, writes)
			}
		})
	}
}

func TestLaterStaleStepStopsPlanBeforeFirstWrite(t *testing.T) {
	notes := resource.Notes
	first, second := writetest.Note("first"), writetest.Note("second")
	first["handle"], first["gramps_id"], second["handle"], second["gramps_id"] = "n1", "N1", "n2", "N2"
	firstAfter, secondAfter := writetest.Note("first edited"), writetest.Note("second edited")
	firstAfter["handle"], firstAfter["gramps_id"], secondAfter["handle"], secondAfter["gramps_id"] = "n1", "N1", "n2", "N2"
	concurrent, _ := resource.Clone(second)
	concurrent["type"] = "General"
	var requests []string
	writer := writetest.Writer(t, func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Method+" "+r.URL.Path)
		switch r.Method + " " + r.URL.Path {
		case "GET /api/notes/n1":
			testcheck.Check(t).Error(json.NewEncoder(w).Encode(first))
		case "GET /api/notes/n2":
			testcheck.Check(t).Error(json.NewEncoder(w).Encode(concurrent))
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	})
	execution, err := testSession(t, writer).Execute(context.Background(), []Step{
		{Type: notes, Before: first, After: firstAfter},
		{Type: notes, Before: second, After: secondAfter},
	})
	var domain *fault.Error
	if err == nil || !strings.Contains(err.Error(), "N2") || !strings.Contains(err.Error(), "(field Type)") || !strings.Contains(err.Error(), "no write sent") || !errors.As(err, &domain) || domain.Code != fault.StaleReviewCode {
		t.Fatalf("stale later step was not reported before writing: %v", err)
	}
	if fmt.Sprint(requests) != "[GET /api/notes/n2]" || len(execution.Records) != 0 || len(execution.Effects) != 0 {
		t.Fatalf("plan wrote or read beyond the stale check: %v, %v", requests, execution)
	}
}

func TestUncertainCreationHasRecoveryHandleAndIsNotReplayed(t *testing.T) {
	for _, failure := range []string{"connection lost", "malformed response", "server error"} {
		t.Run(failure, func(t *testing.T) {
			var mu sync.Mutex
			var handle string
			requests := 0
			writer := writetest.Writer(t, func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				if r.Method == "GET" {
					// Resolving the lost response cannot read the record either.
					w.WriteHeader(503)
					return
				}
				requests++
				var record resource.Object
				testcheck.Check(t).Error(json.NewDecoder(r.Body).Decode(&record))
				handle = record.Str("handle")
				switch failure {
				case "connection lost":
					conn, _, err := w.(http.Hijacker).Hijack()
					if err != nil {
						t.Error(err)
						return
					}
					testcheck.Check(t).Error(conn.Close())
				case "malformed response":
					testcheck.Check(t).Result(fmt.Fprint(w, `{}`))
				case "server error":
					w.WriteHeader(500)
					testcheck.Check(t).Result(fmt.Fprint(w, `{"message":"failed after storing"}`))
				}
			})
			step, _ := Create(resource.Notes, writetest.Note("text"))
			_, err := testSession(t, writer).Execute(context.Background(), []Step{step})
			mu.Lock()
			actualHandle, requestCount := handle, requests
			mu.Unlock()
			decoded, decodeErr := hex.DecodeString(actualHandle)
			if decodeErr != nil || len(decoded) != 16 {
				t.Fatalf("no generated handle in request: %q", actualHandle)
			}
			var outcome *OutcomeError
			if !errors.As(err, &outcome) || len(outcome.Result.Affected) != 1 || outcome.Result.Affected[0].Handle != actualHandle || !strings.Contains(strings.ToLower(strings.Join(outcome.Result.Recovery, "\n")), "grmps notes get "+actualHandle) {
				t.Fatalf("no direct recovery instruction: %v", err)
			}
			if requestCount != 1 {
				t.Fatalf("uncertain creation was replayed: %d requests", requestCount)
			}
		})
	}
}

func TestMultiStepWritePreservesCancellationErrors(t *testing.T) {
	for _, scenario := range []string{"canceled", "expired deadline"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			if scenario == "expired deadline" {
				cancel()
				ctx, cancel = context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
			}
			cancel()
			writer := writetest.Writer(t, func(w http.ResponseWriter, r *http.Request) {
				t.Error("a canceled write plan contacted the server")
				w.WriteHeader(500)
			})
			first, _ := Create(resource.Notes, writetest.Note("first"))
			second, _ := Create(resource.Notes, writetest.Note("second"))
			execution, err := testSession(t, writer).Execute(ctx, []Step{first, second})
			completed := execution.Records
			if len(completed) != 0 || !errors.Is(err, ctx.Err()) || !strings.Contains(err.Error(), "Not started:") {
				t.Fatalf("lost cancellation or plan progress: completed=%v, err=%v", completed, err)
			}
		})
	}
}
