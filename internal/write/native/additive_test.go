package native

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/writetest"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/job"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/lock"
)

func TestNativeAdditiveImportVerifiesExistingRecordsAndReviewedCounts(t *testing.T) {
	for _, mode := range []string{"verified", "changed", "extra", "empty", "unsupported"} {
		t.Run(mode, func(t *testing.T) {
			fixture := &additiveImportServer{t: t, mode: mode}
			server := httptest.NewServer(fixture)
			t.Cleanup(server.Close)
			_, writer, err := gramps.New(gramps.Config{URL: server.URL, Timeout: 5 * time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "header." + base64.RawURLEncoding.EncodeToString([]byte(`{"tree":"one","permissions":["ImportFile","ViewPrivate"]}`)) + ".signature"}}})
			if err != nil {
				t.Fatal(err)
			}
			runtime := write.NewRuntime(writer, filepath.Join(t.TempDir(), "write.lock"))
			file := filepath.Join(t.TempDir(), "export.gramps")
			if err := os.WriteFile(file, []byte("Synthetic export bytes"), 0600); err != nil {
				t.Fatal(err)
			}
			options := ImportOptions{Input: ImportInput{Operation: "import", File: file, Extension: "gramps", TargetTree: "one"}, DryRun: true, Job: job.NativeOptions{Wait: true, MaxWait: 5 * time.Second, PollInterval: time.Millisecond}}
			if mode == "unsupported" {
				options.Input.Extension = "csv"
			}
			preview, err := Import(t.Context(), runtime, options)
			if mode == "unsupported" {
				if err == nil || !strings.Contains(err.Error(), "no \"csv\" importer") {
					t.Fatal("unsupported importer was previewed", err)
				}
				return
			}
			changes := writetest.Document(t, preview.Value).Obj("changes")
			if err != nil || changes.Str("people") != "1" && mode != "empty" || changes["messages"] == nil {
				t.Fatal(preview, err)
			}
			options.DryRun, options.Expect, options.Receipt = false, writetest.Document(t, preview.Value).Str("review_hash"), filepath.Join(t.TempDir(), "receipt.json")
			result, err := Import(t.Context(), runtime, options)
			_, fenceErr := os.Stat(lock.FencePath(runtime.LockPath))
			switch mode {
			case "verified":
				verification := writetest.Document(t, result.Value).Obj("verification")
				if err != nil || !result.Outcome.Verified || verification["existing_unchanged"] != true || verification["counts_match"] != true || !os.IsNotExist(fenceErr) {
					t.Fatal(result, err, fenceErr)
				}
			case "empty":
				if err != nil || result.Outcome.Outcome != "unchanged" || writetest.Document(t, result.Value)["no_dispatch"] != true {
					t.Fatal(result, err)
				}
			default:
				var failure *write.OutcomeError
				if !errors.As(err, &failure) || failure.Result.Outcome != "uncertain" || fenceErr != nil {
					t.Fatal("unreviewed import effect was accepted", result, err, fenceErr)
				}
				receipt, readErr := ReadImportReceipt(t.Context(), options.Receipt)
				if readErr != nil || receipt.State != ReceiptCompletedUnverified {
					t.Fatal(receipt, readErr)
				}
			}
			fixture.mu.Lock()
			defer fixture.mu.Unlock()
			if expected := map[bool]int{true: 0, false: 1}[mode == "empty"]; fixture.dispatches != expected {
				t.Fatal("unexpected dispatch count", fixture.dispatches)
			}
		})
	}
}

func TestNativeImportPreviewRacedByAnotherWriterIsAConflict(t *testing.T) {
	fixture := &additiveImportServer{t: t, mode: "raced"}
	server := httptest.NewServer(fixture)
	t.Cleanup(server.Close)
	_, writer, err := gramps.New(gramps.Config{URL: server.URL, Timeout: 5 * time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "header." + base64.RawURLEncoding.EncodeToString([]byte(`{"tree":"one","permissions":["ImportFile","ViewPrivate"]}`)) + ".signature"}}})
	if err != nil {
		t.Fatal(err)
	}
	runtime := write.NewRuntime(writer, filepath.Join(t.TempDir(), "write.lock"))
	file := filepath.Join(t.TempDir(), "export.gramps")
	if err := os.WriteFile(file, []byte("Synthetic export bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	options := ImportOptions{Input: ImportInput{Operation: "import", File: file, Extension: "gramps", TargetTree: "one"}, DryRun: true, Job: job.NativeOptions{Wait: true, MaxWait: 5 * time.Second, PollInterval: time.Millisecond}}
	_, err = Import(t.Context(), runtime, options)
	var domain *fault.Error
	if !errors.As(err, &domain) || domain.Code != fault.ConflictCode || fixture.dispatches != 0 {
		t.Fatal("a tree changed during the preview read was not a conflict", err)
	}
}

type additiveImportServer struct {
	t          *testing.T
	mu         sync.Mutex
	mode       string
	dispatches int
	imported   bool
	raced      bool
}

func (f *additiveImportServer) counts() resource.Object {
	result := resource.Object{"messages": []any{"Synthetic importer note"}}
	for _, kind := range resource.Types {
		result[kind.Name] = 0
	}
	if f.mode != "empty" {
		result["people"] = 1
	}
	return result
}

func (f *additiveImportServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.URL.Path {
	case "/api/users/-/":
		testcheck.Check(f.t).Result(fmt.Fprint(w, `{"name":"Alice","role":4,"tree":"one"}`))
	case "/api/trees/-":
		testcheck.Check(f.t).Result(fmt.Fprint(w, `{"id":"one"}`))
	case "/api/transactions/history/":
		if f.raced {
			testcheck.Check(f.t).Result(fmt.Fprint(w, `[{"id":8}]`))
			return
		}
		testcheck.Check(f.t).Result(fmt.Fprint(w, `[{"id":7}]`))
	case "/api/importers/":
		testcheck.Check(f.t).Result(fmt.Fprint(w, `[{"extension":"gramps"},{"extension":"ged"}]`))
	case "/api/importers/gramps/file":
		if f.mode == "raced" {
			// Another client commits while the server computes the preview.
			f.raced = true
		}
		if r.URL.Query().Get("dry_run") != "true" {
			f.dispatches++
			f.imported = true
			w.WriteHeader(http.StatusCreated)
		}
		testcheck.Check(f.t).Error(json.NewEncoder(w).Encode(f.counts()))
	case "/api/people/":
		people := []string{`{"handle":"old","gramps_id":"I0001","primary_name":{"first_name":"Ada"},"future":{"exact":9007199254740993}}`}
		if f.imported {
			if f.mode == "changed" {
				people[0] = strings.Replace(people[0], "Ada", "Changed", 1)
			}
			people = append(people, `{"handle":"new","gramps_id":"I0002","primary_name":{"first_name":"Bea"}}`)
			if f.mode == "extra" {
				people = append(people, `{"handle":"other","gramps_id":"I0003","primary_name":{"first_name":"Cy"}}`)
			}
		}
		w.Header().Set("X-Total-Count", fmt.Sprint(len(people)))
		testcheck.Check(f.t).Result(fmt.Fprint(w, "["+strings.Join(people, ",")+"]"))
	default:
		if strings.HasSuffix(r.URL.Path, "/") && r.Method == "GET" {
			w.Header().Set("X-Total-Count", "0")
			testcheck.Check(f.t).Result(fmt.Fprint(w, `[]`))
			return
		}
		f.t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(404)
	}
}
