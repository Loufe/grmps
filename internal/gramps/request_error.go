package gramps

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync"
	"time"
)

// BeforeDispatchError means the requested operation could not have taken
// effect. An authentication request may have failed, or earlier attempts at
// the operation may have been rejected with 401.
type BeforeDispatchError struct {
	err error
}

func (e *BeforeDispatchError) Error() string { return e.err.Error() }
func (e *BeforeDispatchError) Unwrap() error { return e.err }

// RequestError retains the transport failure and the cancellation cause.
// A written request is not evidence that a mutation committed on the server.
type RequestError struct {
	Metric     RequestMetric
	Host       string
	Err        error
	ContextErr error
}

func (e *RequestError) TransportError() string {
	// net/http wraps transport failures with the full URL. Query values are
	// excluded from diagnostics and error output; the original stays unwrap-able.
	var urlErr *url.Error
	if errors.As(e.Err, &urlErr) {
		return urlErr.Op + ": " + urlErr.Err.Error()
	}
	return e.Err.Error()
}

func (e *RequestError) Error() string {
	reason := "failed"
	switch {
	case errors.Is(e.ContextErr, context.Canceled):
		reason = "canceled"
	case errors.Is(e.ContextErr, context.DeadlineExceeded):
		reason = "timed out"
	}
	cause := e.TransportError()
	if e.ContextErr != nil && !errors.Is(e.Err, e.ContextErr) {
		cause += "; " + e.ContextErr.Error()
	}
	return fmt.Sprintf("%s %s on %s %s during %s: %s", e.Metric.Method, e.Metric.Path, e.Host, reason, strings.ReplaceAll(e.Metric.Phase, "_", " "), cause)
}

func (e *RequestError) Unwrap() []error {
	if e.ContextErr == nil {
		return []error{e.Err}
	}
	return []error{e.Err, e.ContextErr}
}

// Transport callbacks can race response reading or run after Do returns.
type requestTrace struct {
	mu      sync.Mutex
	stage   int
	written bool
}

const (
	requestBefore = iota
	requestOpenBody
	requestConnect
	requestSend
	requestWait
	requestRead
	requestComplete
)

var requestPhases = []string{"before_request", "opening_body", "connecting", "sending_request", "awaiting_response", "reading_response", "complete"}

func (t *requestTrace) advance(stage int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if stage > t.stage {
		t.stage = stage
	}
}

func (t *requestTrace) snapshot() (string, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return requestPhases[t.stage], t.written
}

func (t *requestTrace) hooks() *httptrace.ClientTrace {
	return &httptrace.ClientTrace{
		GetConn: func(string) { t.advance(requestConnect) },
		GotConn: func(httptrace.GotConnInfo) { t.advance(requestSend) },
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			if info.Err != nil {
				return
			}
			t.mu.Lock()
			t.written = true
			if t.stage < requestWait {
				t.stage = requestWait
			}
			t.mu.Unlock()
		},
		GotFirstResponseByte: func() { t.advance(requestRead) },
	}
}

// requestAttempt measures one HTTP exchange and wraps its failures with the
// metric, host and any cancellation cause.
type requestAttempt struct {
	ctx     context.Context
	host    string
	started time.Time
	metric  RequestMetric
	trace   *requestTrace
}

func startAttempt(ctx context.Context, method, path, host string, timeout time.Duration) *requestAttempt {
	started := time.Now()
	a := &requestAttempt{host: host, started: started, trace: &requestTrace{stage: requestBefore}}
	a.metric = RequestMetric{Method: method, Path: path, Started: started.UTC(), Timeout: timeout}
	a.metric.Deadline, _ = ctx.Deadline()
	a.metric.Deadline = a.metric.Deadline.UTC()
	a.ctx = httptrace.WithClientTrace(ctx, a.trace.hooks())
	return a
}

func (a *requestAttempt) finish() RequestMetric {
	a.metric.Elapsed, a.metric.Finished = time.Since(a.started), time.Now().UTC()
	a.metric.Phase, a.metric.RequestWritten = a.trace.snapshot()
	return a.metric
}

func (a *requestAttempt) fail(err error) error {
	failed := a.finish()
	failed.Failed = true
	contextErr := a.ctx.Err()
	var stall *StallError
	if errors.As(context.Cause(a.ctx), &stall) {
		err, contextErr = stall, stall
	}
	return &RequestError{Metric: failed, Host: a.host, Err: err, ContextErr: contextErr}
}
