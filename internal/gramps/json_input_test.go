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

func TestCredentialsRejectMalformedJSONWithoutPersistingOrLeakingTokens(t *testing.T) {
	for _, body := range []string{
		`{"access_token":"secret","access_token":"replacement","refresh_token":"refresh"}`,
		"{\"access_token\":\"secret\xff\",\"refresh_token\":\"refresh\"}",
		`{"access_token":"secret","refresh_token":"refresh","future":{"x":0,"x":1}}`,
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { testcheck.Check(t).Result(fmt.Fprint(w, body)) }))
		before := Tokens{Access: "original", Refresh: "refresh"}
		persisted := false
		client, _, err := New(Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: verified, Session: Session{Tokens: before}, OnRefresh: func(Session) error { persisted = true; return nil }})
		if err != nil {
			t.Fatal(err)
		}
		for _, operation := range []func() error{
			func() error { _, err := client.Login(t.Context(), "owner", "password"); return err },
			func() error { return client.refresh(t.Context()) },
		} {
			if err := operation(); err == nil || strings.Contains(err.Error(), "secret") {
				t.Fatal("malformed credential response accepted or leaked", err)
			}
			if client.tokens != before || persisted {
				t.Fatal("malformed credentials changed the session")
			}
		}
		server.Close()
	}
}

func TestTokenClaimsRejectDuplicateNamesAndInvalidUnicode(t *testing.T) {
	for _, claims := range []string{
		`{"tree":"other","tree":"selected"}`,
		`{"tree":"selected","permissions":["view"],"permissions":["edit"]}`,
		"{\"tree\":\"selected\",\"future\":\"\xff\"}",
	} {
		token := "header." + base64.RawURLEncoding.EncodeToString([]byte(claims)) + ".signature"
		if _, err := TokenTree(token); err == nil {
			t.Fatal("malformed tree claim accepted")
		}
		if _, err := TokenPermissions(token); err == nil {
			t.Fatal("malformed permission claims accepted")
		}
	}
}
