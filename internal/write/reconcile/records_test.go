package reconcile

import (
	"errors"
	"io"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/observe"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/write"
)

func TestSavedBatchRecoversMissingHandlesAndRejectsLaterChanges(t *testing.T) {
	for _, mode := range []string{"lost response", "lost unstored", "lost conflict", "changed after write", "conflict", "partial recovery"} {
		t.Run(mode, func(t *testing.T) {
			fake := grampsfake.New(t)
			steps := []planmodel.SavedStep{
				{Type: resource.Sources, After: resource.Object{"handle": "source-a", "title": "Register A"}},
				{Type: resource.Sources, After: resource.Object{"handle": "source-b", "title": "Register B"}},
			}
			if mode == "partial recovery" {
				fake.Seed(t, "sources", resource.Object{"handle": "source-a", "gramps_id": "S1", "title": "Register A"})
			}
			if mode == "conflict" {
				fake.Seed(t, "sources", resource.Object{"handle": "source-b", "title": "Someone else's record"})
			}
			counts := overrideSavedBatch(t, fake, mode)
			_, grampsWriter, err := gramps.New(gramps.Config{URL: fake.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: grampsfake.Token}}})
			if err != nil {
				t.Fatal(err)
			}
			records, err := createSavedBatch(t.Context(), testWriter(t, grampsWriter), steps)
			switch mode {
			case "conflict":
				if err == nil || counts.posts != 0 {
					t.Fatal("preexisting conflict sent a batch", err, counts.posts)
				}
			case "partial recovery":
				if err != nil || len(records) != 2 || counts.sent != 1 || records[0].Str("gramps_id") != "S1" {
					t.Fatal("matching recovered record was recreated", err, counts.sent)
				}
			case "lost response":
				if err != nil || len(records) != 2 || records[1].Str("gramps_id") != "S-source-b" || counts.posts != 1 {
					t.Fatal("stored batch with a lost response was not resolved", err, records)
				}
			case "lost unstored":
				var failure *write.OutcomeError
				if !errors.As(err, &failure) || failure.Result.Outcome != "uncertain" || !write.MayHaveCommitted(err) || len(failure.Result.Affected) != 2 {
					t.Fatal("lost batch with handles still missing was not reported uncertain", err)
				}
			default:
				var failure *write.OutcomeError
				if !errors.As(err, &failure) || failure.Result.Outcome != "uncertain" || len(failure.Result.Affected) != 2 {
					t.Fatal("batch lost uncertain handles", err)
				}
			}
		})
	}
}

type savedBatchRequestCounts struct {
	posts int
	sent  int
}

func overrideSavedBatch(t *testing.T, fake *grampsfake.Server, mode string) *savedBatchRequestCounts {
	t.Helper()
	counts := &savedBatchRequestCounts{}
	fake.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/objects/" {
			next(w, r)
			return
		}
		counts.posts++
		var records []resource.Object
		data, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		if err := jsoninput.Decode(data, &records); err != nil {
			t.Error(err)
		}
		counts.sent += len(records)
		if mode == "lost unstored" {
			http.Error(w, "lost before commit", http.StatusInternalServerError)
			return
		}
		changes := []resource.Object{}
		for _, record := range records {
			record["gramps_id"] = "S-" + record.Str("handle")
			fake.Seed(t, "sources", record)
			changes = append(changes, grampsfake.Transaction(resource.Sources, nil, record))
		}
		if mode == "changed after write" || mode == "lost conflict" {
			fake.Seed(t, "sources", resource.Object{"handle": "source-b", "title": "Wrong value", "change": 99})
		}
		if mode == "lost response" || mode == "lost conflict" {
			http.Error(w, "committed but lost", http.StatusInternalServerError)
			return
		}
		body, err := resource.Encode(changes)
		if err != nil {
			t.Error(err)
			return
		}
		w.WriteHeader(http.StatusCreated)
		if _, err := w.Write(body); err != nil {
			t.Error(err)
		}
	})
	return counts
}

func TestSavedRecordOwnsOneImmediateReadAndCompleteGuard(t *testing.T) {
	for _, mode := range []string{"update", "recovered", "unknown conflict", "missing"} {
		t.Run(mode, func(t *testing.T) {
			fake := grampsfake.New(t)
			before := resource.Object{"handle": "s", "gramps_id": "S1", "title": "Old", "future": resource.Object{"keep": "original"}}
			after, _ := resource.Clone(before)
			after["title"] = "New"
			current, _ := resource.Clone(before)
			switch mode {
			case "recovered":
				current = after
			case "unknown conflict":
				current["future_added"] = true
			}
			if mode != "missing" {
				fake.Seed(t, "sources", current)
			}
			phases := map[string]bool{}
			ctx := observe.With(t.Context(), func(event observe.Event) {
				if event.Kind == "timing" {
					phases[event.Message] = true
				}
			})
			result, recovered, err := executeSavedRecord(ctx, testWriter(t, fake.Writer()), planmodel.Reconciliation{}, planmodel.SavedStep{Type: resource.Sources, Before: before, After: after}, func(planmodel.SavedStep) error {
				t.Fatal("ordinary update saved an unnecessary checkpoint")
				return nil
			})
			reads, puts := recordRequestCounts(fake.Requests(), "/api/sources/s")
			if !phases["record_read"] {
				t.Fatal("immediate reads have no separate timing")
			}
			switch mode {
			case "update":
				if err != nil || recovered || puts != 1 || reads != 1 || !phases["record_write"] || result.Records[0].Obj("future").Str("keep") != "original" {
					t.Fatal("update repeated its guard or read back its response", recovered, reads, puts, result, err)
				}
			case "recovered":
				if err != nil || !recovered || puts != 0 || reads != 1 || phases["record_write"] {
					t.Fatal("already committed update was repeated", recovered, reads, puts, err)
				}
			default:
				if err == nil || recovered || puts != 0 || reads != 1 {
					t.Fatal("conflict or missing record dispatched a write", recovered, reads, puts, err)
				}
				if mode == "unknown conflict" {
					var domain *fault.Error
					if !errors.As(err, &domain) || domain.Code != fault.StaleReviewCode {
						t.Fatal("full original conflict lost its category", err)
					}
				}
			}
		})
	}
}

func TestSavedRecordRejectsEditAfterGalleryCheckpoint(t *testing.T) {
	fake := grampsfake.New(t)
	before := resource.Object{"handle": "s", "gramps_id": "S1", "title": "Old", "media_list": []any{map[string]any{"ref": "a"}, map[string]any{"ref": "b"}}}
	after := resource.Object{"handle": "s", "gramps_id": "S1", "title": "New", "media_list": []any{map[string]any{"ref": "a"}, map[string]any{"ref": "b"}, map[string]any{"ref": "c"}}}
	current := resource.Object{"handle": "s", "gramps_id": "S1", "title": "Old", "media_list": []any{map[string]any{"ref": "b"}, map[string]any{"ref": "a"}}}
	fake.Seed(t, "sources", current)
	const path = "/api/sources/s"
	var checkpoint planmodel.SavedStep
	_, recovered, err := executeSavedRecord(t.Context(), testWriter(t, fake.Writer()), planmodel.Reconciliation{}, planmodel.SavedStep{Type: resource.Sources, Before: before, After: after}, func(adjusted planmodel.SavedStep) error {
		if reads, puts := recordRequestCounts(fake.Requests(), path); reads != 1 || puts != 0 {
			t.Fatal("expected checkpoint between the initial read and reread", reads, puts)
		}
		checkpoint = adjusted
		current["title"] = "Concurrent correction"
		fake.Seed(t, "sources", current)
		return nil
	})
	var domain *fault.Error
	reads, puts := recordRequestCounts(fake.Requests(), path)
	if !errors.As(err, &domain) || domain.Code != fault.StaleReviewCode || recovered || reads != 2 || puts != 0 {
		t.Fatal("expected an immediate reread and stale review without a PUT", recovered, reads, puts, err)
	}
	originalOrder := resource.ReferenceHandles(checkpoint.Before, "media_list")
	pendingOrder := resource.ReferenceHandles(checkpoint.After, "media_list")
	if !slices.Equal(originalOrder, []string{"b", "a"}) || !slices.Equal(pendingOrder, []string{"b", "a", "c"}) {
		t.Fatal("checkpoint did not preserve the stored gallery order", originalOrder, pendingOrder)
	}
	stored := fake.Record(resource.Sources, "s")
	if stored.Str("title") != "Concurrent correction" || !slices.Equal(resource.ReferenceHandles(stored, "media_list"), originalOrder) {
		t.Fatal("stored record did not retain the intervening edit and order", stored)
	}
}

func recordRequestCounts(requests []grampsfake.Request, path string) (reads, puts int) {
	for _, request := range requests {
		if request.Path != path {
			continue
		}
		switch request.Method {
		case http.MethodGet:
			reads++
		case http.MethodPut:
			puts++
		}
	}
	return reads, puts
}
