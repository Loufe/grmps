package endpoint

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestSyncChangesUsesExactBoundedCursorAndNeverAdvancesIncompleteBaseline(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/users/-/":
			testcheck.Check(t).Result(fmt.Fprint(w, `{"name":"Alice"}`))
		case "/api/transactions/history/":
			if r.URL.Query().Get("sort") == "-id" {
				testcheck.Check(t).Result(fmt.Fprint(w, `[{"id":9007199254740995}]`))
				return
			}
			if r.URL.Query().Get("before_id") != "9007199254740996" || r.URL.Query().Get("old") != "true" || r.URL.Query().Get("new") != "true" {
				t.Error("native history interval omitted exact bounds/states", r.URL)
			}
			if r.URL.Query().Get("after_id") == "9007199254740993" {
				testcheck.Check(t).Result(fmt.Fprint(w, `[{"id":9007199254740994,"changes":[{"new_data":{"future":9007199254740993}}]}]`))
			} else {
				testcheck.Check(t).Result(fmt.Fprint(w, `[{"id":9007199254740995,"changes":[]}]`))
			}
		case "/api/transactions/history/9007199254740993":
			testcheck.Check(t).Result(fmt.Fprint(w, `{"id":9007199254740993}`))
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	claims := base64.RawURLEncoding.EncodeToString([]byte(`{"tree":"one","permissions":["ViewPrivate"]}`))
	client, _, err := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "header." + claims + ".signature"}}})
	if err != nil {
		t.Fatal(err)
	}
	bounded, err := SyncChanges(t.Context(), client, "9007199254740993", resource.Paging{Page: 1, Size: 1, Limit: 1})
	if err != nil || bounded.Complete || bounded.BaselineCandidate != "" || bounded.NextAfterID != "9007199254740994" {
		t.Fatal("incomplete read advanced baseline", bounded, err)
	}
	complete, err := SyncChanges(t.Context(), client, "9007199254740993", resource.Paging{Page: 1, Size: 1, All: true})
	if err != nil || !complete.Complete || complete.BaselineCandidate != "9007199254740995" {
		t.Fatal("exact cursor interval not completed", complete, err)
	}
}

func TestSyncReadsReportServerRefusalWithoutViewPrivate(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/users/-/" {
			testcheck.Check(t).Result(fmt.Fprint(w, `{"name":"Alice"}`))
			return
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	defer server.Close()
	claims := base64.RawURLEncoding.EncodeToString([]byte(`{"tree":"one","permissions":["AddObject"]}`))
	client, _, err := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "header." + claims + ".signature"}}})
	if err != nil {
		t.Fatal(err)
	}
	for name, read := range map[string]func() error{
		"status": func() error { _, err := SyncStatus(t.Context(), client); return err },
		"changes": func() error {
			_, err := SyncChanges(t.Context(), client, "0", resource.Paging{Page: 1, Size: 1, All: true})
			return err
		},
		"changes cursor": func() error {
			_, err := SyncChanges(t.Context(), client, "7", resource.Paging{Page: 1, Size: 1, All: true})
			return err
		},
	} {
		var apiErr *gramps.APIError
		if err := read(); !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusForbidden {
			t.Fatal("sync read lost the server's permission refusal", name, err)
		}
	}
	var domain *fault.Error
	if _, err := SyncChanges(t.Context(), client, "-1", resource.Paging{Page: 1, Size: 1, All: true}); !errors.As(err, &domain) || domain.Code != fault.InvalidInputCode {
		t.Fatal("invalid sync cursor was not invalid input", err)
	}
}
