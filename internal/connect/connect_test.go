package connect

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/config"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/write/lock"
)

// accountOptions select a named account under the configuration directory dir.
func accountOptions(dir, account string, timeout, lockTimeout time.Duration) Options {
	getenv := func(key string) string {
		if key == "GRAMPS_CONFIG_DIR" {
			return dir
		}
		return ""
	}
	return Options{Getenv: getenv, Account: account, VerifiedVersion: schema.OpenAPIVersion, Timeout: timeout, LockTimeout: lockTimeout}
}

// clientSignallingRefreshLock opens the saved login's client, whose refresh
// closes started before it waits for the session lock.
func clientSignallingRefreshLock(t *testing.T, options Options) (*gramps.Client, <-chan struct{}) {
	t.Helper()
	login, err := Open(options)
	if err == nil {
		err = login.Load(t.Context())
	}
	server := ""
	if err == nil {
		server, err = login.Server(true)
	}
	session := gramps.Config{}
	if err == nil {
		session, err = login.authenticated(server)
	}
	if err != nil {
		t.Fatal(err)
	}
	started, refreshLock := make(chan struct{}), session.LockRefresh
	session.LockRefresh = func(ctx context.Context) (func(), error) {
		close(started)
		return refreshLock(ctx)
	}
	client, _, err := options.newClient(session)
	if err != nil {
		t.Fatal(err)
	}
	return client, started
}

// accountPath is the named account's session file under dir.
func accountPath(dir, name string) (string, error) {
	return config.Location{Dir: dir}.AccountPath(name)
}

func TestSimultaneousAccountRefreshesReuseRotatedCredentials(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	const count = 4
	var expired, refreshes atomic.Int32
	allExpired := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/token/refresh/" {
			if refreshes.Add(1) != 1 || r.Header.Get("Authorization") != "Bearer refresh" {
				http.Error(w, "refresh token already rotated", http.StatusUnauthorized)
				return
			}
			testcheck.Check(t).Result(fmt.Fprint(w, `{"access_token":"renewed","refresh_token":"rotated"}`))
			return
		}
		if r.URL.Path == "/api/metadata/server/" {
			testcheck.Check(t).Result(fmt.Fprintf(w, `{"gramps_webapi":{"version":%q}}`, grampsfake.APIVersion))
			return
		}
		if r.Header.Get("Authorization") == "Bearer expired" {
			if expired.Add(1) == count {
				close(allExpired)
			}
			select {
			case <-allExpired:
			case <-r.Context().Done():
				return
			}
			w.WriteHeader(http.StatusUnauthorized)
		} else if r.Header.Get("Authorization") != "Bearer renewed" {
			t.Error("unexpected access credential")
		}
		testcheck.Check(t).Result(fmt.Fprint(w, `{}`))
	}))
	t.Cleanup(server.Close)
	path, err := accountPath(dir, "alice")
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{URL: server.URL, Username: "Alice", Tokens: gramps.Tokens{Access: "expired", Refresh: "refresh"}}
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	clients := []*gramps.Client{}
	for range count {
		client, err := Client(t.Context(), accountOptions(dir, "alice", 3*time.Second, 3*time.Second))
		if err != nil {
			t.Fatal(err)
		}
		clients = append(clients, client)
	}
	errors := make(chan error, count)
	var wg sync.WaitGroup
	for _, client := range clients {
		wg.Go(func() {
			_, err := client.Get(t.Context(), "metadata/", nil)
			errors <- err
		})
	}
	wg.Wait()
	close(errors)
	for err := range errors {
		if err != nil {
			t.Fatal("concurrent account refresh failed", err)
		}
	}
	saved, err := config.Load(t.Context(), path)
	if err != nil || refreshes.Load() != 1 || saved.Tokens.Access != "renewed" || saved.Tokens.Refresh != "rotated" {
		t.Fatal("session refresh lost or repeated rotated credentials", refreshes.Load(), err)
	}
}

func TestRefreshLockRechecksRefreshOnlySessionAndDoesNotBlockOtherAccounts(t *testing.T) {
	t.Parallel()
	const timeout = 15 * time.Second
	dir := t.TempDir()
	var refreshes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/token/refresh/" {
			refreshes.Add(1)
			t.Error("refresh used credentials superseded while waiting")
		}
		testcheck.Check(t).Result(fmt.Fprint(w, `{}`))
	}))
	t.Cleanup(server.Close)
	path, _ := accountPath(dir, "alice")
	cfg := config.Config{URL: server.URL, Username: "Alice", Tokens: gramps.Tokens{Refresh: "refresh"}}
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	client, started := clientSignallingRefreshLock(t, accountOptions(dir, "alice", timeout, timeout))
	release, err := lock.Session(t.Context(), path+".session.lock", 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { release() }()
	finished := make(chan error, 1)
	go func() {
		_, err := client.Get(t.Context(), "metadata/", nil)
		finished <- err
	}()
	<-started
	cfg.Tokens = gramps.Tokens{Access: "renewed", Refresh: "rotated"}
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	other, _ := accountPath(dir, "alice-other")
	otherCfg := config.Config{URL: server.URL, Username: "Alice", Tokens: gramps.Tokens{Refresh: "other"}}
	if err := config.Save(other, otherCfg); err != nil {
		t.Fatal(err)
	}
	otherClient, err := Client(t.Context(), accountOptions(dir, "alice-other", timeout, 0))
	if err != nil {
		t.Fatal(err)
	}
	otherCfg.Tokens = gramps.Tokens{Access: "renewed", Refresh: "other"}
	if err := config.Save(other, otherCfg); err != nil {
		t.Fatal(err)
	}
	if _, err := otherClient.Get(t.Context(), "metadata/", nil); err != nil {
		t.Fatal("session refresh lock blocked another account", err)
	}
	release()
	release = func() {}
	if err := <-finished; err != nil || refreshes.Load() != 0 {
		t.Fatal("waiting refresh did not reuse the newest account session", err)
	}
}

func TestQueuedClientReloadsOnlyItsSavedAccount(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"refreshed", "server changed", "user changed", "logged out"} {
		t.Run(change, func(t *testing.T) {
			dir := t.TempDir()
			reads, refreshes := 0, 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/token/refresh/" {
					refreshes++
					w.WriteHeader(429)
					return
				}
				reads++
				if r.Header.Get("Authorization") != "Bearer renewed" {
					w.WriteHeader(401)
				}
				testcheck.Check(t).Result(fmt.Fprint(w, `{}`))
			}))
			defer srv.Close()
			path, err := accountPath(dir, "alice")
			if err != nil {
				t.Fatal(err)
			}
			cfg := config.Config{URL: srv.URL, Username: "Alice", Tokens: gramps.Tokens{Access: "expired", Refresh: "refresh"}}
			if err := config.Save(path, cfg); err != nil {
				t.Fatal(err)
			}
			client, err := Client(t.Context(), accountOptions(dir, "alice", time.Second, 0))
			if err != nil {
				t.Fatal(err)
			}
			cfg.Tokens = gramps.Tokens{Access: "renewed", Refresh: "refresh"}
			switch change {
			case "server changed":
				cfg.URL = "http://different.invalid"
			case "user changed":
				cfg.Username = "bob"
			case "logged out":
				cfg = config.Config{}
			}
			if err := config.Save(path, cfg); err != nil {
				t.Fatal(err)
			}
			_, err = client.Get(context.Background(), "metadata/", nil)
			wantReads := 1
			if change == "refreshed" {
				wantReads = 2
			}
			if (err == nil) != (change == "refreshed") || reads != wantReads || refreshes != 0 {
				t.Fatalf("unexpected account reload: reads=%d refreshes=%d err=%v", reads, refreshes, err)
			}
		})
	}
}

func TestLoginWarnsForUnencryptedRemotePasswords(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		server string
		warn   bool
	}{
		{"http://gramps.example.org/api/", true},
		{"http://user:secret@gramps.example.org:8000/api/", true},
		{"http://192.0.2.20:8000/api/", true},
		{"http://[2001:db8::20]/api/", true},
		{"http://localhost.example.org/api/", true},
		{"https://gramps.example.org/api/", false},
		{"http://localhost:8000/api/", false},
		{"http://LOCALHOST./api/", false},
		{"http://127.0.0.2/api/", false},
		{"http://[::1]:8000/api/", false},
		{"http://[::ffff:127.0.0.1]/api/", false},
	} {
		t.Run(test.server, func(t *testing.T) {
			var diagnostics bytes.Buffer
			if err := WarnInsecureLogin(&diagnostics, test.server); err != nil {
				t.Fatal(err)
			}
			if got := diagnostics.String(); (got != "") != test.warn || test.warn && !strings.Contains(got, "password without encryption") || strings.Contains(got, "secret") {
				t.Fatalf("login warning = %q; want warning %t without credentials", got, test.warn)
			}
		})
	}
	reader, writer := io.Pipe()
	testcheck.Check(t).Error(reader.Close())
	if err := WarnInsecureLogin(writer, "http://gramps.example.org/api/"); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal("failed transport warning lost its write error", err)
	}
}
