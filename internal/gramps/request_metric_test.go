package gramps

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestRequestMetricsExcludeCredentialsBodiesAndQueries(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/token/" {
			testcheck.Check(t).Result(w.Write([]byte(`{"access_token":"PRIVATE_ACCESS_TOKEN","refresh_token":"PRIVATE_REFRESH_TOKEN"}`)))
			return
		}
		if r.Header.Get("Authorization") != "Bearer PRIVATE_ACCESS_TOKEN" {
			t.Error("authentication changed while observing requests")
		}
		testcheck.Check(t).Result(w.Write([]byte(`{"private":"PRIVATE_RESPONSE_BODY"}`)))
	}))
	defer srv.Close()
	metrics := []RequestMetric{}
	observe := func(metric RequestMetric) { metrics = append(metrics, metric) }
	anonymous, _, _ := New(Config{URL: srv.URL, Timeout: time.Second, Version: "test", VerifiedVersion: verified, OnRequest: observe})
	tokens, err := anonymous.Login(context.Background(), "PRIVATE_USERNAME", "PRIVATE_PASSWORD")
	if err != nil {
		t.Fatal(err)
	}
	client, _, _ := New(Config{URL: srv.URL, Timeout: time.Second, Version: "test", VerifiedVersion: verified, Session: Session{Tokens: tokens}, OnRequest: observe})
	if _, err := client.Get(context.Background(), "metadata/", url.Values{"query": {"PRIVATE_QUERY"}}); err != nil {
		t.Fatal(err)
	}
	if len(metrics) != 2 {
		t.Fatal(metrics)
	}
	body := fmt.Sprintf("%+v", metrics)
	if strings.Contains(body, "PRIVATE_") || metrics[0].Path != "/api/token/" || metrics[1].Method != "GET" || metrics[1].Status != 200 || metrics[1].Bytes == 0 || metrics[1].Elapsed < 0 || metrics[1].Failed {
		t.Fatalf("unsafe or inaccurate request metrics: %s", body)
	}
}

func TestRequestMetricsIncludeStreamedBytesAndFailedRequests(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/fail" {
			http.Error(w, "failed", http.StatusServiceUnavailable)
			return
		}
		testcheck.Check(t).Result(w.Write([]byte("original file bytes")))
	}))
	defer srv.Close()
	var metrics []RequestMetric
	client, _, _ := New(Config{URL: srv.URL, Timeout: time.Second, Version: "test", VerifiedVersion: verified, Session: Session{Tokens: Tokens{Access: "test-token"}}, OnRequest: func(metric RequestMetric) { metrics = append(metrics, metric) }})
	var output bytes.Buffer
	response, err := client.Do(context.Background(), Request{Method: "GET", Path: "media/m1/file", Into: &output})
	if err != nil || len(metrics) != 1 || metrics[0].Bytes != response.Size || metrics[0].Bytes != int64(output.Len()) || metrics[0].Failed {
		t.Fatal(response, metrics, err)
	}
	if _, err := client.Get(context.Background(), "fail", nil); err == nil || len(metrics) != 2 || metrics[1].Status != 503 || !metrics[1].Failed || metrics[1].Bytes == 0 {
		t.Fatal(metrics, err)
	}
}
