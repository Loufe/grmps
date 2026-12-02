package gramps

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestRefreshErrorDiscardsServerTextAndRetainsHTTPIdentity(t *testing.T) {
	for _, kind := range []string{"refresh", "sync"} {
		for _, code := range []int{401, 403, 500} {
			t.Run(fmt.Sprintf("%s/%d", kind, code), func(t *testing.T) {
				const secret = "synthetic-private-refresh-secret"
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/api/metadata/" {
						w.WriteHeader(401)
						return
					}
					if r.Method != "POST" || r.URL.Path != "/api/token/"+kind+"/" {
						t.Error("unexpected refresh request", r.Method, r.URL.Path)
					}
					w.WriteHeader(code)
					testcheck.Check(t).Result(fmt.Fprintf(w, `{"message":"credential was %s"}`, secret))
				}))
				defer srv.Close()
				client, _, err := New(Config{URL: srv.URL, Timeout: time.Second, Version: "test", VerifiedVersion: verified})
				if err != nil {
					t.Fatal(err)
				}
				client.tokens = Tokens{Access: "expired", Refresh: secret}
				if kind == "sync" {
					client.tokens = Tokens{Access: "expired", Sync: secret}
				}
				_, err = client.Get(t.Context(), "metadata/", nil)
				var apiErr *APIError
				if err == nil || strings.Contains(err.Error(), secret) || !errors.As(err, &apiErr) || apiErr.StatusCode != code || apiErr.Method != "POST" || apiErr.Path != "/api/token/"+kind+"/" || strings.Contains(apiErr.Message, secret) {
					t.Fatal("unsafe or untyped authentication failure", err)
				}
			})
		}
	}
}

func TestRefreshPreservesCancellationAndTransportDetails(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	client, _, err := New(Config{URL: "http://127.0.0.1:1", Timeout: time.Second, Version: "test", VerifiedVersion: verified})
	if err != nil {
		t.Fatal(err)
	}
	client.tokens.Refresh = "synthetic-secret"
	_, err = client.Get(ctx, "metadata/", nil)
	var requestErr *RequestError
	if !errors.Is(err, context.Canceled) || !errors.As(err, &requestErr) || requestErr.Metric.Method != "POST" || requestErr.Metric.Path != "/api/token/refresh/" {
		t.Fatal("refresh discarded cancellation or transport identity", err)
	}
}

func TestRefreshPartialErrorResponseRetainsDeadlineWithoutEchoingSecret(t *testing.T) {
	const secret = "synthetic-private-refresh-secret"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1000")
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(500)
		testcheck.Check(t).Result(fmt.Fprint(w, secret))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()
	client, _, err := New(Config{URL: srv.URL, Timeout: 100 * time.Millisecond, Version: "test", VerifiedVersion: verified})
	if err != nil {
		t.Fatal(err)
	}
	client.tokens.Refresh = secret
	_, err = client.Get(t.Context(), "metadata/", nil)
	var apiErr *APIError
	var requestErr *RequestError
	if err == nil || strings.Contains(err.Error(), secret) || !errors.Is(err, context.DeadlineExceeded) || !errors.As(err, &apiErr) || apiErr.StatusCode != 500 || !errors.As(err, &requestErr) || requestErr.Metric.Status != 500 {
		t.Fatal("partial refresh response lost redaction or typed failures", err)
	}
}
