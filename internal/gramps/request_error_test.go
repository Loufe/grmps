package gramps

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

type failingTransport func(*http.Request) (*http.Response, error)

func (f failingTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRequestErrorRetainsTransportAndCancellationWithoutQueryLeak(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	client, _, _ := New(Config{URL: "http://localhost", Timeout: time.Second, Version: "test", VerifiedVersion: verified})
	client.http.Transport = failingTransport(func(*http.Request) (*http.Response, error) {
		cancel()
		return nil, io.ErrClosedPipe
	})
	_, err := Writer{client}.Do(ctx, Request{Method: "POST", Path: "objects/", Query: url.Values{"secret": {"PRIVATE_QUERY"}}, NoAuth: true})
	var requestErr *RequestError
	var original *url.Error
	if !errors.As(err, &requestErr) || !errors.As(err, &original) || !errors.Is(err, io.ErrClosedPipe) || !errors.Is(err, context.Canceled) {
		t.Fatal("transport or cancellation cause was discarded", err)
	}
	if strings.Contains(err.Error(), "PRIVATE_QUERY") || !strings.Contains(err.Error(), "closed pipe") || !strings.Contains(err.Error(), "canceled during connecting") {
		t.Fatal("unsafe or misleading request error", err)
	}
}

func TestRequestTimeoutDistinguishesAcknowledgmentFromResponseBody(t *testing.T) {
	for _, bodyStarted := range []bool{false, true} {
		t.Run(map[bool]string{false: "awaiting response", true: "reading response"}[bodyStarted], func(t *testing.T) {
			var writes atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				testcheck.Check(t).Result(io.Copy(io.Discard, r.Body))
				writes.Add(1)
				if bodyStarted {
					w.WriteHeader(200)
					testcheck.Check(t).Result(w.Write([]byte("abc")))
					w.(http.Flusher).Flush()
				}
				<-r.Context().Done()
			}))
			defer server.Close()
			client, _, _ := New(Config{URL: server.URL, Timeout: 100 * time.Millisecond, Version: "test", VerifiedVersion: verified})
			var metric RequestMetric
			client.config.OnRequest = func(m RequestMetric) { metric = m }
			_, err := Writer{client}.Do(t.Context(), Request{Method: "POST", Path: "objects/", Body: []byte("[]"), NoAuth: true})
			var requestErr *RequestError
			phase := "awaiting_response"
			if bodyStarted {
				phase = "reading_response"
			}
			if !errors.Is(err, context.DeadlineExceeded) || !errors.As(err, &requestErr) || writes.Load() != 1 || !metric.RequestWritten || metric.Phase != phase || requestErr.Metric.Phase != phase {
				t.Fatal("request was replayed or its phase was lost", metric, writes.Load(), err)
			}
			if metric.Timeout != 100*time.Millisecond || metric.Started.IsZero() || !metric.Finished.After(metric.Started) || !metric.Deadline.After(metric.Started) || !metric.Failed || !requestErr.Metric.Failed {
				t.Fatal("timeout lacked accurate attempt timing", metric, requestErr.Metric)
			}
			if bodyStarted && (metric.Status != 200 || metric.Bytes != 3) || !bodyStarted && metric.Status != 0 {
				t.Fatal("response state was inaccurate", metric)
			}
			if strings.Contains(err.Error(), "cannot reach") {
				t.Fatal("timeout claimed the server was unreachable", err)
			}
		})
	}
}
