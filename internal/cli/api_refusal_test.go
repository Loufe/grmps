package cli

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/config"
	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/native"
)

// refusalServer fails the test for any request other than an identity read.
func refusalServer(t *testing.T) ([]string, string) {
	t.Helper()
	cleanEnvironment(t)
	path := filepath.Join(t.TempDir(), "session.json")
	lockPath := testSharedWriteLockPath(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.Path == "/api/users/-/" {
			testcheck.Check(t).Result(fmt.Fprint(w, `{"name":"Alice","role":4,"tree":"one"}`))
			return
		}
		t.Error("refused request reached the server", r.Method, r.URL.Path)
		w.WriteHeader(500)
	}))
	t.Cleanup(server.Close)
	claims := base64.RawURLEncoding.EncodeToString([]byte(`{"tree":"one","permissions":[]}`))
	if err := config.Save(path, config.Config{URL: server.URL, Username: "Alice", Tokens: gramps.Tokens{Access: "header." + claims + ".signature"}}); err != nil {
		t.Fatal(err)
	}
	return []string{"--url", server.URL, "--config", path, "--lock-timeout", "0"}, lockPath
}

func TestRawAPIRefusesRoutesReservedForTypedCommands(t *testing.T) {
	t.Parallel()
	for route, command := range map[string]string{"transactions/": "grmps sync", "objects/delete/": "TYPE delete", "objects/delete-by-handle/": "TYPE delete", "transactions/history/42/undo": "grmps history undo", "trees/-/repair": "grmps tree repair", "trees/one/migrate": "grmps tree migrate", "media/archive/upload/zip": "grmps media import-archive", "importers/gramps/file?dry_run=true": "grmps import file", "importers/gramps/file/restore": "grmps tree restore"} {
		for _, dryRun := range []bool{false, true} {
			t.Run(fmt.Sprint(route, dryRun), func(t *testing.T) {
				base, _ := refusalServer(t)
				args := append(slices.Clone(base), "api", "POST", route, "--data", `[]`)
				if dryRun {
					args = append(args, "--dry-run")
				}
				_, _, err := execute(t, "", args...)
				var domain *fault.Error
				if !errors.As(err, &domain) || domain.Code != fault.InvalidInputCode || !strings.Contains(err.Error(), command) {
					t.Fatal("reserved route was not refused", err)
				}
			})
		}
	}
	base, lockPath := refusalServer(t)
	stored, err := config.Load(t.Context(), base[3])
	if err != nil {
		t.Fatal(err)
	}
	_, writer, err := gramps.New(gramps.Config{URL: base[1], Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: stored.Tokens}})
	if err != nil {
		t.Fatal(err)
	}
	session, err := (write.NewRuntime(writer, lockPath)).Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	_, err = native.RawAPI(t.Context(), session, gramps.Request{Method: "POST", Path: "transactions/", Body: []byte(`[]`)})
	var outcome *write.OutcomeError
	if !errors.As(err, &outcome) || outcome.Result.Outcome != "unchanged" || !strings.Contains(err.Error(), "grmps sync") {
		t.Fatal("session sent a native transaction", err)
	}
}
