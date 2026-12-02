package gramps

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestNormalizeURL(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"http://localhost:8003", "http://localhost:8003/api/"},
		{"http://localhost:8003/api/", "http://localhost:8003/api/"},
		{"https://EXAMPLE.COM/genealogy/", "https://example.com/genealogy/api/"},
	} {
		got, err := NormalizeURL(tc.input)
		if err != nil || got != tc.want {
			t.Errorf("NormalizeURL(%q) = %q, %v; want %q", tc.input, got, err, tc.want)
		}
	}
	for _, input := range []string{"localhost:8003", "file:///tmp/x", "http://user:pass@example.com", "http://example.com/?jwt=secret", "http://example.com/#x", "http://example.com/a/%2e%2e"} {
		if _, err := NormalizeURL(input); err == nil {
			t.Errorf("accepted invalid URL %q", input)
		}
	}
}

func TestLoginAndRefresh(t *testing.T) {
	const version = "v1.2.3-test"
	reads, refreshes := 0, 0
	srv := httptest.NewServer(reportingVersion(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("User-Agent"); got != "grmps/"+version {
			t.Errorf("User-Agent = %q; want version %s", got, version)
		}
		switch r.URL.Path {
		case "/api/token/":
			if r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Authorization") != "" {
				t.Error("incorrect login request")
			}
			var credentials map[string]string
			if err := json.NewDecoder(r.Body).Decode(&credentials); err != nil {
				t.Error(err)
			}
			if credentials["username"] != "owner" || credentials["password"] != "secret" {
				t.Error("incorrect credentials")
			}
			testcheck.Check(t).Result(fmt.Fprint(w, `{"access_token":"expired","refresh_token":"refresh"}`))
		case "/api/token/refresh/":
			refreshes++
			if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer refresh" {
				t.Error("incorrect refresh request")
			}
			testcheck.Check(t).Result(fmt.Fprint(w, `{"access_token":"renewed"}`))
		case "/api/metadata/":
			reads++
			if r.Header.Get("Authorization") == "Bearer expired" {
				w.WriteHeader(http.StatusUnauthorized)
				testcheck.Check(t).Result(fmt.Fprint(w, `{"message":"Token has expired"}`))
				return
			}
			if r.Header.Get("Authorization") != "Bearer renewed" {
				t.Error("missing renewed token")
			}
			testcheck.Check(t).Result(fmt.Fprint(w, `{"name":"Test Tree"}`))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	anonymous, _, err := New(Config{URL: srv.URL, Timeout: time.Second, Version: version, VerifiedVersion: verified})
	if err != nil {
		t.Fatal(err)
	}
	tokens, err := anonymous.Login(context.Background(), "owner", "secret")
	if err != nil {
		t.Fatal(err)
	}
	var saved Tokens
	client, _, _ := New(Config{URL: srv.URL, Timeout: time.Second, Version: version, VerifiedVersion: verified, Session: Session{Tokens: tokens}, OnRefresh: func(session Session) error { saved = session.Tokens; return nil }})
	resp, err := client.Get(context.Background(), "metadata/", nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(resp.Body) != `{"name":"Test Tree"}` || reads != 2 || refreshes != 1 {
		t.Fatalf("incorrect retry: data=%s reads=%d refreshes=%d", resp.Body, reads, refreshes)
	}
	if saved != (Tokens{Access: "renewed", Refresh: "refresh"}) {
		t.Fatalf("incorrect saved tokens: %#v", saved)
	}
}

func TestRefreshRetriesOnlyOnce(t *testing.T) {
	reads, refreshes := 0, 0
	srv := httptest.NewServer(reportingVersion(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/token/refresh/" {
			refreshes++
			testcheck.Check(t).Result(fmt.Fprint(w, `{"access_token":"still-rejected"}`))
			return
		}
		reads++
		w.WriteHeader(401)
		testcheck.Check(t).Result(fmt.Fprint(w, `{"message":"Rejected"}`))
	}))
	defer srv.Close()
	client, _, _ := New(Config{URL: srv.URL, Timeout: time.Second, Version: "test", VerifiedVersion: verified})
	client.tokens = Tokens{Access: "expired", Refresh: "refresh"}
	_, err := client.Get(context.Background(), "people/", nil)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != 401 || reads != 2 || refreshes != 1 {
		t.Fatalf("unexpected retries: %v reads=%d refreshes=%d", err, reads, refreshes)
	}
}

func TestEndpointAndQueryEncoding(t *testing.T) {
	client, _, _ := New(Config{URL: "https://example.com/genealogy/", Timeout: time.Second, Version: "test", VerifiedVersion: verified})
	u, err := client.endpoint("/api/search/?sort=-change", url.Values{"query": {"José & Mary"}, "type": {"person,family"}})
	if err != nil {
		t.Fatal(err)
	}
	if u.Path != "/genealogy/api/search/" || u.Query().Get("query") != "José & Mary" || u.Query().Get("type") != "person,family" || u.Query().Get("sort") != "-change" {
		t.Fatalf("incorrect endpoint %s", u)
	}
	for _, path := range []string{"https://other.example/api/", "//other.example/x", "../token/", "%2e%2e/token/", "people/../../x", "people/#fragment", "people/\\.."} {
		if _, err := client.endpoint(path, nil); err == nil {
			t.Errorf("accepted invalid path %q", path)
		}
	}
}

func TestRedirectDoesNotLeakToken(t *testing.T) {
	leaked := false
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { leaked = true }))
	defer target.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer source.Close()
	client, _, _ := New(Config{URL: source.URL, Timeout: time.Second, Version: "test", VerifiedVersion: verified})
	client.tokens.Access = "private-token"
	_, err := client.Get(context.Background(), "people/", nil)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != 307 || leaked {
		t.Fatalf("redirect was not refused: %v leaked=%v", err, leaked)
	}
}

func TestServerErrorIsNotRetried(t *testing.T) {
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.WriteHeader(500)
		testcheck.Check(t).Result(fmt.Fprint(w, `{"message":"Database unavailable"}`))
	}))
	defer srv.Close()
	client, _, _ := New(Config{URL: srv.URL, Timeout: time.Second, Version: "test", VerifiedVersion: verified})
	client.tokens = Tokens{Access: "token", Refresh: "refresh"}
	_, err := Writer{client}.Do(context.Background(), Request{Method: "POST", Path: "people/", Body: []byte(`{}`)})
	if err == nil || !strings.Contains(err.Error(), "Database unavailable") || requests != 1 {
		t.Fatalf("unexpected result %v requests=%d", err, requests)
	}
}

func TestRequestTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer srv.Close()
	client, _, _ := New(Config{URL: srv.URL, Timeout: 20 * time.Millisecond, Version: "test", VerifiedVersion: verified})
	_, err := client.Do(context.Background(), Request{Method: "GET", Path: "openapi.json", NoAuth: true})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected timeout, got %v", err)
	}
}

func TestBinaryUploadPreservedAfterRefresh(t *testing.T) {
	payload := []byte{0xff, 0, 0xd8, 0xfe}
	requests := 0
	srv := httptest.NewServer(reportingVersion(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/token/refresh/" {
			testcheck.Check(t).Result(fmt.Fprint(w, `{"access_token":"renewed"}`))
			return
		}
		requests++
		body, _ := io.ReadAll(r.Body)
		if !bytes.Equal(body, payload) || r.Header.Get("Content-Type") != "image/jpeg" {
			t.Errorf("binary body or content type changed during refresh")
		}
		if r.Header.Get("Authorization") == "Bearer expired" {
			w.WriteHeader(401)
			return
		}
		testcheck.Check(t).Result(fmt.Fprint(w, `{}`))
	}))
	defer srv.Close()
	client, _, _ := New(Config{URL: srv.URL, Timeout: time.Second, Version: "test", VerifiedVersion: verified})
	client.tokens = Tokens{Access: "expired", Refresh: "refresh"}
	if _, err := (Writer{client}).Do(context.Background(), Request{Method: "POST", Path: "media/", Body: payload, ContentType: "image/jpeg"}); err != nil || requests != 2 {
		t.Fatalf("binary refresh failed: %v requests=%d", err, requests)
	}
}

func TestErrorMessageFormats(t *testing.T) {
	for body, want := range map[string]string{
		`{"error":{"code":422,"message":"query: profile: not one of self, all"}}`: "query: profile: not one of self, all",
		`{"message":"Database unavailable"}`:                                      "Database unavailable",
		`{"error":"bad token"}`:                                                   "bad token",
		`{"code":404,"status":"Not Found"}`:                                       "Unprocessable Entity",
		`<html>proxy error</html>`:                                                "Unprocessable Entity",
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(422)
			testcheck.Check(t).Result(fmt.Fprint(w, body))
		}))
		client, _, _ := New(Config{URL: srv.URL, Timeout: time.Second, Version: "test", VerifiedVersion: verified})
		_, err := client.Do(context.Background(), Request{Method: "GET", Path: "people/", NoAuth: true})
		srv.Close()
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Message != want {
			t.Errorf("%s: got %v; want %q", body, err, want)
		}
	}
}

func TestNetworkErrorNamesServer(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	host := srv.Listener.Addr().String()
	srv.Close()
	client, _, _ := New(Config{URL: srv.URL, Timeout: time.Second, Version: "test", VerifiedVersion: verified})
	_, err := client.Do(context.Background(), Request{Method: "GET", Path: "metadata/", NoAuth: true})
	var requestErr *RequestError
	if !errors.As(err, &requestErr) || requestErr.Host != host || requestErr.Metric.Phase != "connecting" || requestErr.Metric.RequestWritten || !strings.Contains(err.Error(), "failed during connecting") {
		t.Fatalf("unexpected error %v", err)
	}
}

func TestValidationErrorDetails(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{
			`{"message":"Validation error","errors":{"query":{"pagesize":["Must be greater than 0."]}}}`,
			"Validation error; query.pagesize: Must be greater than 0.",
		},
		{
			`{"errors":{"query":{"sort":["Unknown field."],"pagesize":["Must be greater than 0."]},"json":{"handle":["Missing data."]}}}`,
			"json.handle: Missing data.; query.pagesize: Must be greater than 0.; query.sort: Unknown field.",
		},
		{
			`{"error":{"message":"Record rejected","errors":{"json":{"name":["Required.","Too short."]}}}}`,
			"Record rejected; json.name: Required.; json.name: Too short.",
		},
		{
			`{"message":"Bad query","errors":{"query":{"ignored":null,"also_ignored":{},"name":[]}}}`,
			"Bad query",
		},
	} {
		t.Run(tc.want, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(422)
				testcheck.Check(t).Result(fmt.Fprint(w, tc.body))
			}))
			defer server.Close()
			client, _, _ := New(Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: verified})
			_, err := client.Do(context.Background(), Request{Method: "GET", Path: "people/", NoAuth: true})
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.Message != tc.want {
				t.Fatalf("validation details lost: %v; want %q", err, tc.want)
			}
		})
	}
}

// The server's argument parser reports {"error": {"message", "messages"}};
// the fields replace its punctuation-stripped rendering of the same messages.
func TestValidationErrorFields(t *testing.T) {
	body := `{"error":{"code":422,"message":"query: generation_depth: Must be greater than or equal to 1 and less than or equal to 9., token: Shorter than minimum length 1.","messages":{"query":{"generation_depth":["Must be greater than or equal to 1 and less than or equal to 9."],"token":["Shorter than minimum length 1."]}}}}`
	for _, redact := range []bool{false, true} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(422)
			testcheck.Check(t).Result(fmt.Fprint(w, body))
		}))
		client, _, _ := New(Config{URL: server.URL, Timeout: time.Second, Version: "test", VerifiedVersion: verified})
		_, err := client.Do(context.Background(), Request{Method: "GET", Path: "anniversaries.ics", NoAuth: true, RedactResponse: redact})
		server.Close()
		var apiErr *APIError
		if !errors.As(err, &apiErr) {
			t.Fatalf("redact=%v: unexpected error %v", redact, err)
		}
		depth := []string{"Must be greater than or equal to 1 and less than or equal to 9."}
		want := "query.generation_depth: " + depth[0] + "; query.token: Shorter than minimum length 1."
		wantFields := map[string][]string{"query.generation_depth": depth, "query.token": {"Shorter than minimum length 1."}}
		if redact {
			want = "Unprocessable Entity; query.generation_depth: " + depth[0]
			wantFields = map[string][]string{"query.generation_depth": depth}
		}
		if apiErr.Message != want || !reflect.DeepEqual(apiErr.Fields, wantFields) {
			t.Errorf("redact=%v: got %q %v; want %q %v", redact, apiErr.Message, apiErr.Fields, want, wantFields)
		}
		if redacted := apiErr.Redacted(); redacted.Message != "Unprocessable Entity; query.generation_depth: "+depth[0] || len(redacted.Fields) != 1 {
			t.Errorf("redact=%v: Redacted kept %q %v", redact, redacted.Message, redacted.Fields)
		}
	}
}

func TestValidationErrorDetailsAreBounded(t *testing.T) {
	details := map[string]any{}
	for i := range 12 {
		details[fmt.Sprintf("field%02d", i)] = []string{"Required."}
	}
	data, err := json.Marshal(map[string]any{"errors": details})
	if err != nil {
		t.Fatal(err)
	}
	message := errorText(errorDetails(data))
	if strings.Count(message, "Required.") != 8 || !strings.HasSuffix(message, "additional validation details omitted") || strings.Contains(message, "field08") {
		t.Fatalf("unbounded or unstable field errors: %q", message)
	}
	// Repeated paths can amplify a small JSON response when flattened. Keep
	// the rendered message within the response budget and on a rune boundary.
	data, err = json.Marshal(map[string]any{"errors": map[string]any{
		strings.Repeat("é", 700): []string{"one", "two", "three", "four"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(data) > maxAPIErrorBytes {
		t.Fatal("test response exceeds the error-body budget")
	}
	message = errorText(errorDetails(data))
	if len(message) > maxAPIErrorBytes || !utf8.ValidString(message) || !strings.HasSuffix(message, "…") {
		t.Fatalf("field-path amplification produced an invalid or oversized message: bytes=%d valid=%v", len(message), utf8.ValidString(message))
	}
}
