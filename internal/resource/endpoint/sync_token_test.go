package endpoint

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestSyncTokenListExcludesSecretsAndUnknownFields(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/"+SyncTokenPath {
			t.Error("wrong token scope", r.URL)
		}
		testcheck.Check(t).Result(w.Write([]byte(`[{"id":9007199254740993,"label":" laptop\nold ","created_at":"2026-01-01T00:00:00","last_used_at":null,"token":"synthetic-secret","future":"synthetic-secret"}]`)))
	}))
	defer server.Close()
	client, _, _ := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "token"}}})
	tokens, err := SyncTokens(t.Context(), client)
	if err != nil {
		t.Fatal(err)
	}
	body, err := resource.Encode(tokens)
	if err != nil || !strings.Contains(string(body), "9007199254740993") || strings.Contains(string(body), "synthetic-secret") || len(tokens) != 1 || tokens[0].Label != " laptop\nold " {
		t.Fatal("metadata list lost exact IDs or stored labels, or exposed secret fields", err)
	}
}

func TestSyncTokenListRejectsMalformedMetadataWithoutEcho(t *testing.T) {
	for _, body := range []string{`null`, `{"token":"synthetic-secret"}`, `[{"id":1,"label":"device","created_at":"now"},{"id":1,"label":"device","created_at":"now"}]`, `[{"id":0,"label":"device","created_at":"now"}]`} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { testcheck.Check(t).Result(w.Write([]byte(body))) }))
		client, _, _ := gramps.New(gramps.Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "token"}}})
		_, err := SyncTokens(t.Context(), client)
		server.Close()
		if err == nil || strings.Contains(err.Error(), "synthetic-secret") {
			t.Fatal("invalid token metadata accepted or echoed", err)
		}
	}
}
