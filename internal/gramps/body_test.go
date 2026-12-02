package gramps

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

type trackedBody struct {
	io.Reader
	closed chan struct{}
	once   sync.Once
	closes atomic.Int32
}

func (b *trackedBody) Close() error {
	b.closes.Add(1)
	b.once.Do(func() { close(b.closed) })
	return nil
}
func requireBodyClosed(t *testing.T, body *trackedBody) {
	t.Helper()
	select {
	case <-body.closed:
		if count := body.closes.Load(); count != 1 {
			t.Fatalf("request stream closed %d times; want exactly once", count)
		}
	case <-time.After(time.Second):
		t.Fatal("request stream was not closed")
	}
}

func TestStreamBodyReplayAndOwnership(t *testing.T) {
	for _, status := range []int{200, 401, 500, 307} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			payload := []byte{0, 255, 1, 0, 42}
			sends, refreshes := 0, 0
			server := httptest.NewServer(reportingVersion(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/token/refresh/" {
					refreshes++
					testcheck.Check(t).Result(fmt.Fprint(w, `{"access_token":"fresh"}`))
					return
				}
				sends++
				data, err := io.ReadAll(r.Body)
				if err != nil || !bytes.Equal(data, payload) || r.ContentLength != int64(len(payload)) || r.Header.Get("Content-Type") != "application/octet-stream" {
					t.Error("stream changed", data, err, r.ContentLength)
				}
				if status == 401 && sends == 2 {
					w.WriteHeader(200)
				} else {
					w.WriteHeader(status)
				}
				testcheck.Check(t).Result(fmt.Fprint(w, `{}`))
			}))
			defer server.Close()
			client, _, _ := New(Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: verified})
			client.tokens = Tokens{Access: "old", Refresh: "refresh"}
			streams := []*trackedBody{}
			_, err := Writer{client}.Do(context.Background(), Request{Method: "POST", Path: "media/", ContentType: "application/octet-stream", ContentLength: int64(len(payload)), OpenBody: func() (io.ReadCloser, error) {
				b := &trackedBody{Reader: bytes.NewReader(payload), closed: make(chan struct{})}
				streams = append(streams, b)
				return b, nil
			}})
			attempts := 1
			if status == 401 {
				attempts = 2
			}
			if sends != attempts || len(streams) != attempts || refreshes != attempts-1 || (err == nil) != (status == 200 || status == 401) {
				t.Fatal("unexpected replay", sends, refreshes, len(streams), err)
			}
			for _, b := range streams {
				requireBodyClosed(t, b)
			}
		})
	}
}

func TestStreamBodyRejectsInvalidRequestsBeforeOpening(t *testing.T) {
	client, _, _ := New(Config{URL: "http://localhost:1", Timeout: time.Second, Version: "test", VerifiedVersion: verified})
	client.tokens.Access = "test"
	opened := 0
	factory := func() (io.ReadCloser, error) { opened++; return nil, errors.New("open failed") }
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, req := range []Request{
		{Method: "POST", Path: "media/", Body: []byte{}, OpenBody: factory},
		{Method: "POST", Path: "media/", OpenBody: factory, ContentLength: -2},
		{Method: "POST", Path: "../media", OpenBody: factory},
	} {
		if _, err := (Writer{client}).Do(context.Background(), req); err == nil {
			t.Fatal("invalid request accepted")
		}
	}
	if _, err := (Writer{client}).Do(ctx, Request{Method: "POST", Path: "media/", OpenBody: factory}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if opened != 0 {
		t.Fatal("opened before validation", opened)
	}
	if _, err := (Writer{client}).Do(context.Background(), Request{Method: "POST", Path: "media/", OpenBody: factory}); err == nil || opened != 1 {
		t.Fatal("factory error lost", err, opened)
	}
}

type blockedBody struct {
	started   chan struct{}
	closed    chan struct{}
	once      sync.Once
	closeOnce sync.Once
}

func (b *blockedBody) Read([]byte) (int, error) {
	b.once.Do(func() { close(b.started) })
	<-b.closed
	return 0, io.ErrClosedPipe
}
func (b *blockedBody) Close() error { b.closeOnce.Do(func() { close(b.closed) }); return nil }

func TestCancellationClosesStreamWithoutReplay(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Cancellation truncates the body; server teardown can close the socket
		// before this handler finishes reading the canceled request.
		if _, err := io.Copy(io.Discard, r.Body); err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, net.ErrClosed) {
			t.Error(err)
		}
	}))
	defer server.Close()
	client, _, _ := New(Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: verified})
	client.tokens = Tokens{Access: "test", Refresh: "test"}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	body := &blockedBody{started: make(chan struct{}), closed: make(chan struct{})}
	opened := 0
	done := make(chan error, 1)
	go func() {
		_, err := Writer{client}.Do(ctx, Request{Method: "POST", Path: "media/", ContentLength: 1, OpenBody: func() (io.ReadCloser, error) { opened++; return body, nil }})
		done <- err
	}()
	select {
	case <-body.started:
	case <-time.After(time.Second):
		t.Fatal("body was not read")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || opened != 1 {
			t.Fatal("canceled stream replayed", err, opened)
		}
	case <-time.After(time.Second):
		t.Fatal("canceled upload did not return")
	}
	select {
	case <-body.closed:
	case <-time.After(time.Second):
		t.Fatal("canceled upload leaked body")
	}
}

func TestStreamTimeoutClosesBlockedBody(t *testing.T) {
	for _, tc := range []struct {
		name           string
		request, total time.Duration
	}{
		{name: "request timeout", request: 100 * time.Millisecond},
		{name: "earlier caller deadline", request: time.Second, total: 100 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				// Canceling the upload deliberately truncates this request body.
				if _, err := io.Copy(io.Discard, r.Body); err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
					t.Error(err)
				}
			}))
			defer server.Close()
			client, _, _ := New(Config{URL: server.URL, Timeout: tc.request, Version: "test", VerifiedVersion: verified})
			client.tokens = Tokens{Access: "test", Refresh: "test"}
			ctx := context.Background()
			if tc.total > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, tc.total)
				defer cancel()
			}
			body := &blockedBody{started: make(chan struct{}), closed: make(chan struct{})}
			// Release the synthetic blocked reader even when testing a broken
			// implementation. Normal ownership remains with the client.
			defer func() {
				testcheck.Check(t).Error(body.Close())
				client.http.CloseIdleConnections()
			}()
			opened := 0
			done := make(chan error, 1)
			go func() {
				_, err := Writer{client}.Do(ctx, Request{Method: "POST", Path: "media/", ContentLength: 1, OpenBody: func() (io.ReadCloser, error) { opened++; return body, nil }})
				done <- err
			}()
			select {
			case <-body.started:
			case <-time.After(time.Second):
				t.Fatal("request body was not read")
			}
			select {
			case err := <-done:
				if !errors.Is(err, context.DeadlineExceeded) || opened != 1 {
					t.Fatal("request did not time out without replay", err, opened)
				}
			case <-time.After(500 * time.Millisecond):
				t.Fatal("timeout did not unblock request body")
			}
			select {
			case <-body.closed:
			default:
				t.Fatal("timed-out request body was not closed")
			}
		})
	}
}

func TestStreamFactoryFailureAfterRefreshStopsReplay(t *testing.T) {
	sends, refreshes, opens := 0, 0, 0
	server := httptest.NewServer(reportingVersion(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/token/refresh/" {
			refreshes++
			testcheck.Check(t).Result(fmt.Fprint(w, `{"access_token":"fresh"}`))
			return
		}
		sends++
		testcheck.Check(t).Result(io.Copy(io.Discard, r.Body))
		w.WriteHeader(401)
	}))
	defer server.Close()
	client, _, _ := New(Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: verified})
	client.tokens = Tokens{Access: "old", Refresh: "refresh"}
	body := &trackedBody{Reader: bytes.NewBufferString("abc"), closed: make(chan struct{})}
	unavailable := errors.New("snapshot unavailable")
	_, err := Writer{client}.Do(context.Background(), Request{Method: "POST", Path: "media/", ContentLength: 3, OpenBody: func() (io.ReadCloser, error) {
		opens++
		if opens == 2 {
			return nil, unavailable
		}
		return body, nil
	}})
	var before *BeforeDispatchError
	if !errors.As(err, &before) || !errors.Is(err, unavailable) || sends != 1 || refreshes != 1 || opens != 2 {
		t.Fatal("reopen failure replayed write", err, sends, refreshes, opens)
	}
	requireBodyClosed(t, body)
}

func TestStreamUnknownAndEmptyLengths(t *testing.T) {
	for _, length := range []int64{-1, 0} {
		t.Run(fmt.Sprint(length), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				data, err := io.ReadAll(r.Body)
				if err != nil || length == 0 && len(data) != 0 || length == -1 && string(data) != "abc" {
					t.Error("wrong body length", data, err)
				}
				testcheck.Check(t).Result(fmt.Fprint(w, `{}`))
			}))
			defer server.Close()
			client, _, _ := New(Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: verified})
			client.tokens.Access = "test"
			body := &trackedBody{Reader: bytes.NewBufferString("abc"), closed: make(chan struct{})}
			if _, err := (Writer{client}).Do(context.Background(), Request{Method: "POST", Path: "media/", ContentLength: length, OpenBody: func() (io.ReadCloser, error) { return body, nil }}); err != nil {
				t.Fatal(err)
			}
			requireBodyClosed(t, body)
		})
	}
}
