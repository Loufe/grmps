package gramps

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestSavedSessionReloadBeforeRefresh(t *testing.T) {
	for _, tc := range []struct {
		name             string
		latest           Tokens
		loadErr          error
		status           int
		sends, refreshes int
		wantErr          bool
	}{
		{"already renewed", Tokens{Access: "renewed", Refresh: "new-refresh"}, nil, 200, 2, 0, false},
		{"unchanged expired", Tokens{Access: "expired", Refresh: "refresh"}, nil, 200, 2, 1, false},
		{"newer expired", Tokens{Access: "newer-expired", Refresh: "new-refresh"}, nil, 200, 3, 1, false},
		{"renewed write fails", Tokens{Access: "renewed", Refresh: "new-refresh"}, nil, 500, 2, 0, true},
		{"reload fails", Tokens{}, errors.New("unreadable session"), 200, 1, 0, true},
		{"logged out", Tokens{}, nil, 200, 1, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := []byte{0, 255, 42}
			sends, refreshes, reloads := 0, 0, 0
			server := httptest.NewServer(reportingVersion(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/token/refresh/" {
					refreshes++
					if r.Header.Get("Authorization") != "Bearer "+tc.latest.Refresh {
						t.Error("refresh did not use the latest saved session")
					}
					testcheck.Check(t).Result(fmt.Fprint(w, `{"access_token":"renewed"}`))
					return
				}
				sends++
				body, err := io.ReadAll(r.Body)
				if err != nil || !bytes.Equal(body, payload) || r.Method != "POST" {
					t.Error("authentication replay changed the write")
				}
				if r.Header.Get("Authorization") != "Bearer renewed" {
					w.WriteHeader(401)
				} else {
					w.WriteHeader(tc.status)
				}
				testcheck.Check(t).Result(fmt.Fprint(w, `{}`))
			}))
			defer server.Close()
			client, _, _ := New(Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: verified})
			client.tokens = Tokens{Access: "expired", Refresh: "refresh"}
			ctx := t.Context()
			client.config.ReloadSession = func(reloadCtx context.Context) (Session, error) {
				if reloadCtx != ctx {
					t.Error("session reload lost request context")
				}
				reloads++
				return Session{Tokens: tc.latest}, tc.loadErr
			}
			var streams []*trackedBody
			_, err := Writer{client}.Do(ctx, Request{Method: "POST", Path: "media/", ContentLength: int64(len(payload)), OpenBody: func() (io.ReadCloser, error) {
				stream := &trackedBody{Reader: bytes.NewReader(payload), closed: make(chan struct{})}
				streams = append(streams, stream)
				return stream, nil
			}})
			if sends != tc.sends || refreshes != tc.refreshes || reloads != 1 || len(streams) != sends || (err != nil) != tc.wantErr {
				t.Fatalf("unexpected replay: sends=%d refreshes=%d reloads=%d err=%v", sends, refreshes, reloads, err)
			}
			for _, stream := range streams {
				requireBodyClosed(t, stream)
			}
		})
	}
}
