package contract_test

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/Loufe/grmps/internal/config"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write/reconcile"
)

func TestReconciliationBatchContract(t *testing.T) {
	requireContract(t)
	original := startServer(t)
	target, _ := url.Parse(original.base[1])
	reverse := httputil.NewSingleHostReverseProxy(target)
	var loseResponse atomic.Bool
	var batches atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && r.URL.Path == "/api/objects/" {
			batches.Add(1)
			if loseResponse.Swap(false) {
				recorder := httptest.NewRecorder()
				reverse.ServeHTTP(recorder, r)
				if recorder.Code != http.StatusCreated {
					t.Errorf("batch failed before response loss: %s", recorder.Body.String())
				}
				http.Error(w, "response lost after commit", 500)
				return
			}
		}
		reverse.ServeHTTP(w, r)
	}))
	defer proxy.Close()
	s := original
	s.base = append([]string{}, original.base...)
	s.base[1] = proxy.URL
	cfg, err := config.Load(t.Context(), s.base[3])
	if err != nil {
		t.Fatal(err)
	}
	cfg.URL = proxy.URL + "/api/"
	if err := config.Save(s.base[3], cfg); err != nil {
		t.Fatal(err)
	}
	operations := []planmodel.Operation{}
	for i := range 10 {
		if i%2 == 0 {
			operations = append(operations, planmodel.Operation{Type: "source", Key: fmt.Sprintf("record%d", i), Input: resource.Object{"title": fmt.Sprintf("Register %d", i)}})
		} else {
			operations = append(operations, planmodel.Operation{Type: "note", Key: fmt.Sprintf("record%d", i), Input: resource.Object{"type": "General", "text": resource.Object{"string": fmt.Sprintf("Transcription %d", i)}}})
		}
	}
	operations = append(operations, planmodel.Operation{Type: "citation", Key: "citation", Input: resource.Object{"source_handle": "$record8", "page": "12"}})
	request, _ := resource.Encode(resource.Object{"operations": operations})
	path := filepath.Join(t.TempDir(), "plan.json")
	s.command(t, string(request), "reconcile", "prepare", "--input", "@-", "--output", path)
	// The first batch commits but its response is lost; one read of its
	// planned handles establishes it and apply continues.
	loseResponse.Store(true)
	result := s.written(t, "", "reconcile", "apply", path)
	if loseResponse.Load() || result.Str("completed") != "11" || batches.Load() != 2 {
		t.Fatal("lost batch response repeated the committed batch or lost progress", result, batches.Load())
	}
	plan, err := reconcile.Load(t.Context(), path)
	if err != nil || plan.Completed != len(plan.Steps) {
		t.Fatal("batch progress missing", err)
	}
	for _, step := range plan.Steps {
		if step.Stored == nil || step.Stored.Str("gramps_id") == "" {
			t.Fatal("batch omitted stored record or assigned ID", step)
		}
	}
	if original.stored(t, resource.Citations, plan.Results["citation"].Handle).Str("source_handle") != plan.Results["record8"].Handle {
		t.Fatal("batch dependency lost")
	}
	before := batches.Load()
	if repeated := s.command(t, "", "reconcile", "apply", path); repeated.Str("outcome") != "unchanged" || batches.Load() != before {
		t.Fatal("completed batch sent new writes", repeated)
	}

	// The native endpoint must roll back the entire transaction on an add
	// failure, including objects added before the failing duplicate handle.
	body, _ := resource.Encode([]resource.Object{
		{"_class": "Source", "handle": "0123456789abcdef0123456789abcdef", "title": "Must roll back"},
		{"_class": "Source", "handle": plan.Results["record0"].Handle, "title": "Duplicate handle"},
	})
	if _, err := original.writer.Do(t.Context(), gramps.Request{Method: "POST", Path: "objects/", Body: body}); err == nil {
		t.Fatal("duplicate batch accepted")
	}
	if _, err := resource.Stored(t.Context(), original.client, resource.Sources, "0123456789abcdef0123456789abcdef"); !resource.IsNotFound(err) {
		t.Fatal("rejected native batch partially committed", err)
	}
}

func TestIndependentNotesBeforeUpdatesContract(t *testing.T) {
	requireContract(t)
	original := startServer(t)
	target, _ := url.Parse(original.base[1])
	reverse := httputil.NewSingleHostReverseProxy(target)
	var loseResponse atomic.Bool
	var batches atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && r.URL.Path == "/api/objects/" {
			batches.Add(1)
			if loseResponse.Swap(false) {
				recorder := httptest.NewRecorder()
				reverse.ServeHTTP(recorder, r)
				if recorder.Code != http.StatusCreated {
					t.Errorf("ordered batch failed before response loss: %s", recorder.Body.String())
				}
				http.Error(w, "committed ordered notes; response lost", 500)
				return
			}
		}
		reverse.ServeHTTP(w, r)
	}))
	defer proxy.Close()
	s := original
	s.base = append([]string{}, original.base...)
	s.base[1] = proxy.URL
	cfg, err := config.Load(t.Context(), s.base[3])
	if err != nil {
		t.Fatal(err)
	}
	cfg.URL = proxy.URL + "/api/"
	if err := config.Save(s.base[3], cfg); err != nil {
		t.Fatal(err)
	}
	owners := []planmodel.Operation{}
	for i := range 8 {
		owners = append(owners, planmodel.Operation{Type: "source", Key: fmt.Sprintf("owner%d", i), Input: resource.Object{"title": fmt.Sprintf("Existing register %d", i)}})
	}
	request, _ := resource.Encode(resource.Object{"operations": owners})
	baselinePath := filepath.Join(t.TempDir(), "baseline.json")
	s.command(t, string(request), "reconcile", "prepare", "--input", "@-", "--output", baselinePath)
	s.command(t, "", "reconcile", "apply", baselinePath, "--batch-size", "4")
	baseline, err := reconcile.Load(t.Context(), baselinePath)
	if err != nil {
		t.Fatal(err)
	}
	operations := []planmodel.Operation{}
	for i := range 8 {
		operations = append(operations, planmodel.Operation{Type: "note", Key: fmt.Sprintf("note%d", i), Input: resource.Object{"type": "General", "text": resource.Object{"string": fmt.Sprintf("Source fields %d", i)}}, To: []string{"source:" + baseline.Results[fmt.Sprintf("owner%d", i)].Handle}})
	}
	request, _ = resource.Encode(resource.Object{"operations": operations})
	path := filepath.Join(t.TempDir(), "plan.json")
	s.command(t, string(request), "reconcile", "prepare", "--input", "@-", "--output", path)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	preview := s.command(t, "", "reconcile", "apply", path, "--batch-size", "4", "--dry-run")
	if preview.Obj("batching").Str("create_batches") != "2" || preview.Obj("batching").Str("updates") != "8" || preview.Str("notes_ordered_first") != "8" {
		t.Fatal("dry run hid singleton note transactions", preview)
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(before, after) {
		t.Fatal("dry run changed the executing plan", err)
	}
	batches.Store(0)
	loseResponse.Store(true)
	result := s.written(t, "", "reconcile", "apply", path, "--batch-size", "4")
	if loseResponse.Load() || result.Str("completed") != "16" || batches.Load() != 2 {
		t.Fatal("ordered recovery repeated creations", result, batches.Load())
	}
	final, err := reconcile.Load(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 8 {
		if final.Steps[i].Type != resource.Notes {
			t.Fatal("note ordering lost its saved order", final.Steps[i])
		}
	}
	for i := range 8 {
		owner := original.stored(t, resource.Sources, baseline.Results[fmt.Sprintf("owner%d", i)].Handle)
		links := owner["note_list"].([]any)
		if len(links) != 1 || links[0] != final.Results[fmt.Sprintf("note%d", i)].Handle {
			t.Fatal("ordered note lost its owner", owner)
		}
	}
	s.command(t, "", "reconcile", "check", path)
}
