package cli

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/config"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestAutomaticRefreshErrorsDoNotExposeCredentials(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"refresh", "sync"} {
		for _, format := range []string{"text", "json"} {
			t.Run(kind+"/"+format, func(t *testing.T) {
				cleanEnvironment(t)
				const secret = "synthetic-private-refresh-secret"
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/api/token/"+kind+"/" {
						w.WriteHeader(500)
						testcheck.Check(t).Result(fmt.Fprintf(w, `{"message":"server echoed %s"}`, secret))
						return
					}
					w.WriteHeader(401)
				}))
				defer srv.Close()
				tokens := gramps.Tokens{Access: "expired", Refresh: secret}
				if kind == "sync" {
					tokens = gramps.Tokens{Access: "expired", Sync: secret}
				}
				path := filepath.Join(t.TempDir(), "session.json")
				if err := config.Save(path, config.Config{URL: srv.URL, Tokens: tokens}); err != nil {
					t.Fatal(err)
				}
				var out, stderr bytes.Buffer
				err := Run(t.Context(), "test", []string{"--config", path, "--error-format", format, "people", "get", "handle:h"}, Streams{Out: &out, Err: &stderr}, environment(t))
				if err == nil || strings.Contains(err.Error()+out.String()+stderr.String(), secret) || !strings.Contains(stderr.String(), "/api/token/"+kind+"/") || !strings.Contains(stderr.String(), "500") {
					t.Fatal("refresh exposed credentials or hid useful HTTP details", err, out.String(), stderr.String())
				}
			})
		}
	}
}
