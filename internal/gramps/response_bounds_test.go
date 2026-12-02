package gramps

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

type responseTransportFunc func(*http.Request) (*http.Response, error)

func (f responseTransportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type closeTrackingResponseBody struct {
	io.Reader
	closed bool
}

func (b *closeTrackingResponseBody) Close() error {
	b.closed = true
	return nil
}

func TestResponseBodyCloses(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusBadGateway} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			client, _, err := New(Config{URL: "https://example.invalid", Timeout: time.Second, VerifiedVersion: verified})
			if err != nil {
				t.Fatal(err)
			}
			body := &closeTrackingResponseBody{Reader: strings.NewReader("{}")}
			client.http.Transport = responseTransportFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: status, Body: body}, nil
			})
			_, err = client.Do(t.Context(), Request{Method: http.MethodGet, Path: "metadata/", NoAuth: true})
			if (err != nil) != (status == http.StatusBadGateway) {
				t.Fatalf("status %d: unexpected error %v", status, err)
			}
			if !body.closed {
				t.Fatal("response body remained open")
			}
		})
	}
}

func TestBufferedResponseLimit(t *testing.T) {
	for _, tc := range []struct {
		name          string
		size          int
		contentLength bool
		tooLarge      bool
	}{
		{name: "exactly at limit", size: 16},
		{name: "exactly at limit with length", size: 16, contentLength: true},
		{name: "over limit", size: 17, tooLarge: true},
		{name: "over limit with length", size: 17, contentLength: true, tooLarge: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := bytes.Repeat([]byte("x"), tc.size)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.contentLength {
					w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
				} else {
					w.(http.Flusher).Flush() // chunked: length unknown until read
				}
				testcheck.Check(t).Result(w.Write(payload))
			}))
			defer srv.Close()
			client, _, _ := New(Config{URL: srv.URL, Timeout: time.Second, Version: "test", VerifiedVersion: verified})
			client.maxResponseBytes = 16
			var metric RequestMetric
			client.config.OnRequest = func(m RequestMetric) { metric = m }
			response, err := client.Do(t.Context(), Request{Method: "GET", Path: "people/", NoAuth: true})
			var tooLarge *ResponseTooLargeError
			if !tc.tooLarge {
				if err != nil || !bytes.Equal(response.Body, payload) || metric.Failed {
					t.Fatal("body at the limit was rejected", err, metric)
				}
				return
			}
			if !errors.As(err, &tooLarge) || tooLarge.Limit != 16 || !metric.Failed {
				t.Fatal("oversized body was not rejected", err, metric)
			}
			if message := err.Error(); !strings.Contains(message, "GET /api/people/") || !strings.Contains(message, "16 bytes") {
				t.Fatal("limit error does not name the request and limit", message)
			}
		})
	}
	if message := (&ResponseTooLargeError{Method: "GET", Path: "/api/people/", Limit: defaultMaxResponseBytes}).Error(); !strings.Contains(message, "256 MiB") {
		t.Fatal("default limit is not human-readable", message)
	}
}

// slowWriter can delay every write longer than the client timeout. It has no
// ReadFrom, so io.Copy calls Write.
type slowWriter struct {
	data  bytes.Buffer
	delay time.Duration
}

func (w *slowWriter) Write(p []byte) (int, error) {
	time.Sleep(w.delay)
	return w.data.Write(p)
}

func (w *slowWriter) Len() int { return w.data.Len() }

func TestStreamedResponseTimeouts(t *testing.T) {
	const timeout = 100 * time.Millisecond
	chunk := []byte("0123456789")
	steady := func(w http.ResponseWriter, r *http.Request, chunks int, gap time.Duration) {
		for range chunks {
			if _, err := w.Write(chunk); err != nil {
				return
			}
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
				return
			case <-time.After(gap):
			}
		}
	}
	for _, tc := range []struct {
		name    string
		handler func(http.ResponseWriter, *http.Request)
		into    func() *slowWriter
		waiting string // empty means success
		bytes   int
		phase   string
	}{
		{
			// 12 chunks 30 ms apart take far longer than the 100 ms timeout.
			name:    "slow but steady",
			handler: func(w http.ResponseWriter, r *http.Request) { steady(w, r, 12, 30*time.Millisecond) },
			bytes:   12 * len(chunk),
		},
		{
			name:    "slow destination is not idle",
			handler: func(w http.ResponseWriter, r *http.Request) { steady(w, r, 3, 0) },
			into:    func() *slowWriter { return &slowWriter{delay: 2 * timeout} },
			bytes:   3 * len(chunk),
		},
		{
			name: "stalled body",
			handler: func(w http.ResponseWriter, r *http.Request) {
				steady(w, r, 2, 10*time.Millisecond)
				<-r.Context().Done()
			},
			waiting: "response bytes", bytes: 2 * len(chunk), phase: "reading_response",
		},
		{
			name:    "stalled headers",
			handler: func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() },
			waiting: "response headers", phase: "awaiting_response",
		},
		{
			name: "stalled error body",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusServiceUnavailable)
				w.(http.Flusher).Flush()
				<-r.Context().Done()
			},
			waiting: "response bytes", phase: "reading_response",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				tc.handler(w, r)
			}))
			defer srv.Close()
			client, _, _ := New(Config{URL: srv.URL, Timeout: timeout, Version: "test", VerifiedVersion: verified})
			client.tokens.Access = "test"
			output := &slowWriter{}
			if tc.into != nil {
				output = tc.into()
			}
			started := time.Now()
			response, err := client.Do(t.Context(), Request{Method: "GET", Path: "reports/r/file/processed/a.pdf", Into: output})
			elapsed := time.Since(started)
			if requests.Load() != 1 {
				t.Fatal("streamed download was retried", requests.Load())
			}
			if tc.waiting == "" {
				if err != nil || response.Size != int64(tc.bytes) || output.Len() != tc.bytes {
					t.Fatal("steady stream failed", err, output.Len())
				}
				if elapsed <= timeout {
					t.Fatal("test transfer did not outlast the request timeout", elapsed)
				}
				return
			}
			var stall *StallError
			var requestErr *RequestError
			if !errors.As(err, &stall) || stall.Waiting != tc.waiting || stall.Timeout != timeout || !errors.Is(err, context.DeadlineExceeded) || !errors.As(err, &requestErr) {
				t.Fatal("stall was not reported as an idle timeout", err)
			}
			if requestErr.Metric.Phase != tc.phase || !strings.Contains(err.Error(), "timed out during "+strings.ReplaceAll(tc.phase, "_", " ")+": no "+tc.waiting+" for 100ms") {
				t.Fatal("stall error is unclear", err)
			}
			if output.Len() != tc.bytes || elapsed > 2*time.Second {
				t.Fatal("stall lost received bytes or was not bounded", output.Len(), elapsed)
			}
		})
	}
}

func TestStreamedResponseHonorsCallerDeadline(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for {
			if _, err := w.Write([]byte("x")); err != nil {
				return
			}
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
				return
			case <-time.After(10 * time.Millisecond):
			}
		}
	}))
	defer srv.Close()
	client, _, _ := New(Config{URL: srv.URL, Timeout: time.Second, Version: "test", VerifiedVersion: verified})
	client.tokens.Access = "test"
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	var output bytes.Buffer
	_, err := client.Do(ctx, Request{Method: "GET", Path: "media/archive/a.zip", Into: &output})
	var stall *StallError
	if !errors.Is(err, context.DeadlineExceeded) || errors.As(err, &stall) || output.Len() == 0 {
		t.Fatal("endless steady stream ignored the caller deadline", err, output.Len())
	}
}

// steadyBody yields one chunk per Read after a gap, outlasting the client timeout.
type steadyBody struct {
	chunks int
	gap    time.Duration
}

func (b *steadyBody) Read(p []byte) (int, error) {
	if b.chunks == 0 {
		return 0, io.EOF
	}
	time.Sleep(b.gap)
	b.chunks--
	return copy(p, "0123456789"), nil
}

func (b *steadyBody) Close() error { return nil }

func TestStreamedUploadTimeouts(t *testing.T) {
	const timeout = 100 * time.Millisecond
	for _, tc := range []struct {
		name    string
		handler func(http.ResponseWriter, *http.Request, <-chan struct{})
		body    func() io.ReadCloser
		length  int64
		waiting string // empty means success
	}{
		{
			// 12 chunks 30 ms apart take far longer than the 100 ms timeout.
			name: "slow but steady",
			handler: func(w http.ResponseWriter, r *http.Request, done <-chan struct{}) {
				testcheck.Check(t).Result(io.Copy(io.Discard, r.Body))
				testcheck.Check(t).Result(io.WriteString(w, `{}`))
			},
			body:   func() io.ReadCloser { return &steadyBody{chunks: 12, gap: 30 * time.Millisecond} },
			length: 120,
		},
		{
			// The server never reads, so the transport blocks writing once the
			// connection buffers fill and stops reading the body. Without a
			// body read the server cannot observe the disconnect, so each
			// handler waits for the test to finish instead.
			name:    "stalled upload",
			handler: func(w http.ResponseWriter, r *http.Request, done <-chan struct{}) { <-done },
			body:    func() io.ReadCloser { return io.NopCloser(io.LimitReader(zeroReader{}, 1<<30)) },
			length:  1 << 30,
			waiting: "request body progress",
		},
		{
			name: "stalled headers after upload",
			handler: func(w http.ResponseWriter, r *http.Request, done <-chan struct{}) {
				testcheck.Check(t).Result(io.Copy(io.Discard, r.Body))
				<-done
			},
			body:    func() io.ReadCloser { return io.NopCloser(strings.NewReader("abc")) },
			length:  3,
			waiting: "response headers",
		},
		{
			name: "stalled response after upload",
			handler: func(w http.ResponseWriter, r *http.Request, done <-chan struct{}) {
				testcheck.Check(t).Result(io.Copy(io.Discard, r.Body))
				testcheck.Check(t).Result(w.Write([]byte("{")))
				w.(http.Flusher).Flush()
				<-done
			},
			body:    func() io.ReadCloser { return io.NopCloser(strings.NewReader("abc")) },
			length:  3,
			waiting: "response bytes",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			done := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { tc.handler(w, r, done) }))
			defer srv.Close()
			defer close(done)
			client, _, _ := New(Config{URL: srv.URL, Timeout: timeout, Version: "test", VerifiedVersion: verified})
			client.tokens.Access = "test"
			started := time.Now()
			response, err := Writer{client}.Do(t.Context(), Request{Method: "POST", Path: "media/", ContentType: "application/octet-stream", ContentLength: tc.length, OpenBody: func() (io.ReadCloser, error) { return tc.body(), nil }})
			elapsed := time.Since(started)
			if tc.waiting == "" {
				if err != nil || string(response.Body) != `{}` {
					t.Fatal("steady upload failed", err)
				}
				if elapsed <= timeout {
					t.Fatal("test upload did not outlast the request timeout", elapsed)
				}
				return
			}
			var stall *StallError
			if !errors.As(err, &stall) || stall.Waiting != tc.waiting || stall.Timeout != timeout || !errors.Is(err, context.DeadlineExceeded) {
				t.Fatal("upload stall was not reported as an idle timeout", err)
			}
			if elapsed > 5*time.Second {
				t.Fatal("upload stall was not bounded", elapsed)
			}
		})
	}
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}
