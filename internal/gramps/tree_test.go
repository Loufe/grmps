package gramps

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func treeJWT(tree string) string {
	return "header." + base64.RawURLEncoding.EncodeToString(fmt.Appendf(nil, `{"tree":%q}`, tree)) + ".signature"
}

func TestTreeGuardRejectsRefreshBeforePersistenceOrReplay(t *testing.T) {
	requests := 0
	saved := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Path == "/api/token/refresh/" {
			testcheck.Check(t).Result(fmt.Fprintf(w, `{"access_token":%q}`, treeJWT("other")))
			return
		}
		w.WriteHeader(401)
	}))
	defer server.Close()
	client, _, _ := New(Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: verified})
	client.config.Tree = "selected"
	client.tokens = Tokens{Access: treeJWT("selected"), Refresh: "refresh"}
	client.config.OnRefresh = func(Session) error { saved = true; return nil }
	_, err := client.Get(t.Context(), "people/", nil)
	if err == nil || !strings.Contains(err.Error(), "selected tree") || requests != 2 || saved {
		t.Fatal("tree drift persisted or replayed", requests, saved, err)
	}
	client.tokens.Access = treeJWT("other")
	_, err = client.Get(t.Context(), "people/", nil)
	if err == nil || requests != 2 {
		t.Fatal("wrong initial tree reached server", err)
	}
}

func TestPersistentSyncTokensRenewWithoutRefreshCredentials(t *testing.T) {
	exchanges := 0
	reads := 0
	server := httptest.NewServer(reportingVersion(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/token/sync/" {
			exchanges++
			if r.Header.Get("Authorization") != "" {
				t.Error("unexpected bearer")
			}
			testcheck.Check(t).Result(fmt.Fprintf(w, `{"access_token":%q}`, treeJWT("selected")))
			return
		}
		reads++
		if reads == 1 {
			w.WriteHeader(401)
			return
		}
		testcheck.Check(t).Result(fmt.Fprint(w, `{}`))
	}))
	defer server.Close()
	client, _, _ := New(Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: verified})
	client.config.Tree = "selected"
	client.tokens = Tokens{Sync: "persistent"}
	_, err := client.Get(t.Context(), "people/", nil)
	if err != nil || exchanges != 2 || reads != 2 || client.tokens.Sync != "persistent" {
		t.Fatal("persistent renewal failed", exchanges, reads, err)
	}
}
