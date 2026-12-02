package gramps

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestOIDCLoginURLKeepsAdvertisedOriginAndTree(t *testing.T) {
	for _, tc := range []struct {
		name, advertised, tree, want string
	}{
		{"public proxy", "https://public.example.org/gramps/api/oidc/login/?provider=native", "", "https://public.example.org/gramps/api/oidc/login/?provider=native"},
		{"tree argument", "https://public.example.org/api/oidc/login/?provider=native", "family A & B/é", "https://public.example.org/api/oidc/login/?provider=native&tree=family+A+%26+B%2F%C3%A9"},
		{"advertised tree", "https://public.example.org/api/oidc/login/?tree=tree-one&provider=native", "", "https://public.example.org/api/oidc/login/?provider=native&tree=tree-one"},
		{"same tree", "https://public.example.org/api/oidc/login/?provider=native&tree=tree-one", "tree-one", "https://public.example.org/api/oidc/login/?provider=native&tree=tree-one"},
		{"local http", "http://localhost:8000/api/oidc/login/?provider=native", "", "http://localhost:8000/api/oidc/login/?provider=native"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := OIDCLoginURL(tc.advertised, "native", tc.tree)
			if err != nil || got != tc.want {
				t.Fatal("advertised login routing changed", got, err)
			}
		})
	}
}

func TestOIDCLoginURLRejectsInvalidOrConflictingDiscovery(t *testing.T) {
	for _, advertised := range []string{
		"", "/api/oidc/login/?provider=native", "javascript:alert(1)",
		"https://user:SECRET@public.example.org/api/oidc/login/?provider=native",
		"https://public.example.org/api/oidc/login/?provider=native#SECRET",
		"https://public.example.org/api/oidc/login/?provider=native&access_token=SECRET",
		"https://public.example.org/api/oidc/login/?provider=native&tree=tree-one&tree=tree-one",
		"https://public.example.org/api/oidc/login/?provider=native&tree=",
		"https://public.example.org/api/oidc/login/?provider=other",
		"https://public.example.org/api/oidc/login/?provider=native&provider=native",
		"https://public.example.org/api/oidc/login/",
		"https://public.example.org/api/oidc/login/?provider=native&tree=%ZZSECRET",
		"https://public.example.org/api/oidc/login/?provider=native;SECRET",
		"https://public.example.org/prefix/../api/oidc/login/?provider=native",
		"https://public.example.org/prefix/%2e%2e/api/oidc/login/?provider=native",
		"https://public.example.org/%5c/api/oidc/login/?provider=native",
		"https://public.example.org/other?provider=native",
		"https://public.example.org/api/oidc/login/?provider=native&tree=tree-other",
	} {
		got, err := OIDCLoginURL(advertised, "native", "tree-one")
		if err == nil || got != "" || strings.Contains(err.Error(), "SECRET") {
			t.Fatal("invalid discovery accepted or echoed", err)
		}
	}
}

func TestExchangeOIDCCodeReturnsPairAndRedactsFailures(t *testing.T) {
	failed := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		if r.URL.Path != "/api/oidc/tokens/" || r.Method != http.MethodPost || r.Header.Get("Authorization") != "" || json.NewDecoder(r.Body).Decode(&body) != nil || body["code"] != "CODE" {
			t.Error("incorrect OIDC exchange request", r.URL.Path, body)
		}
		if failed {
			w.WriteHeader(http.StatusBadRequest)
			testcheck.Check(t).Result(fmt.Fprint(w, `{"message":"bad code CODE SECRET"}`))
			return
		}
		testcheck.Check(t).Result(fmt.Fprint(w, `{"access_token":"access","refresh_token":"refresh"}`))
	}))
	defer srv.Close()
	client, _, err := New(Config{URL: srv.URL, Timeout: time.Second, Version: "test", VerifiedVersion: verified})
	if err != nil {
		t.Fatal(err)
	}
	tokens, err := client.ExchangeOIDCCode(t.Context(), "CODE")
	if err != nil || tokens != (Tokens{Access: "access", Refresh: "refresh"}) || client.tokens != (Tokens{}) {
		t.Fatal("exchange lost its pair or changed the client session", tokens, client.tokens, err)
	}
	failed = true
	var apiErr *APIError
	if _, err := client.ExchangeOIDCCode(t.Context(), "CODE"); !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusBadRequest || strings.Contains(err.Error(), "SECRET") {
		t.Fatal("failed exchange was not a redacted API error", err)
	}
}
