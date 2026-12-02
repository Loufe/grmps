package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestOIDCLoginUsesAdvertisedPublicOriginWithoutSendingSession(t *testing.T) {
	t.Parallel()
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Method != http.MethodGet || r.URL.Path != "/api/oidc/config/" || r.Header.Get("Authorization") != "" {
			t.Error("login discovery sent an unexpected request or session")
		}
		testcheck.Check(t).Result(fmt.Fprint(w, `{"enabled":true,"providers":[{"id":"native","name":"Native","login_url":"https://public.example.org/gramps/api/oidc/login/?provider=native","future":9007199254740993}]}`))
	}))
	defer server.Close()
	client, _, err := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "PRIVATE_SESSION_TOKEN"}}})
	if err != nil {
		t.Fatal(err)
	}
	value, err := runOIDCLogin(t.Context(), client, oidcLoginOptions{tree: "tree-one"})
	if err != nil || value.LoginURL != "https://public.example.org/gramps/api/oidc/login/?provider=native&tree=tree-one" || value.SessionSaved || value.CLICallbackSupported || requests != 1 {
		t.Fatal("native discovery changed routing or dispatched login", value, err, requests)
	}
}

func TestOIDCLoginRejectsAmbiguousMissingAndUnsafeDiscovery(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, config string
		opts         oidcLoginOptions
	}{
		{"choose provider", `{"enabled":true,"providers":[{"id":"one"},{"id":"two"}]}`, oidcLoginOptions{}},
		{"duplicate provider", `{"enabled":true,"providers":[{"id":"native"},{"id":"native"}]}`, oidcLoginOptions{provider: "native"}},
		{"missing login URL", `{"enabled":true,"providers":[{"id":"native"}]}`, oidcLoginOptions{}},
		{"unsafe login URL", `{"enabled":true,"providers":[{"id":"native","login_url":"https://SECRET@public.example.org/api/oidc/login/?provider=native"}]}`, oidcLoginOptions{}},
		{"disabled", `{"enabled":false}`, oidcLoginOptions{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				if r.Method != http.MethodGet || r.URL.Path != "/api/oidc/config/" {
					t.Error("failed discovery dispatched login")
				}
				testcheck.Check(t).Result(fmt.Fprint(w, tc.config))
			}))
			defer server.Close()
			client, _, err := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion})
			if err != nil {
				t.Fatal(err)
			}
			value, err := runOIDCLogin(t.Context(), client, tc.opts)
			if err == nil || value != nil || requests != 1 || strings.Contains(err.Error(), "SECRET") {
				t.Fatal("invalid discovery accepted or echoed", value, err, requests)
			}
		})
	}
}
