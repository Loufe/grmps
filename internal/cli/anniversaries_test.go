package cli

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestCalendarCredentialSurvivesReadbackFailureAndNeverLeaks(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	var mu sync.Mutex
	active, writes := false, 0
	secret := "synthetic-calendar-secret"
	server := httptest.NewServer(grampsfake.Handler(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/users/-/":
			testcheck.Check(t).Result(fmt.Fprint(w, `{"name":"Alice","tree":"one"}`))
		case "/api/" + endpoint.CalendarTokenPath:
			if r.Method == "POST" {
				writes++
				active = true
				testcheck.Check(t).Result(fmt.Fprintf(w, `{"active":true,"token":%q}`, secret))
				return
			}
			if active {
				w.WriteHeader(503)
				testcheck.Check(t).Result(fmt.Fprintf(w, `{"message":%q}`, secret))
				return
			}
			testcheck.Check(t).Result(fmt.Fprint(w, `{"active":false}`))
		case "/api/anniversaries.ics":
			if r.URL.Query().Get("token") != secret {
				t.Error("private calendar credential not sent correctly")
			}
			w.WriteHeader(401)
			testcheck.Check(t).Result(fmt.Fprintf(w, `{"message":%q}`, "echo "+secret))
		default:
			t.Errorf("unexpected calendar request %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	setEnv(t, "GRAMPS_TOKEN", "opaque")
	base := []string{"--url", server.URL, "--config", filepath.Join(t.TempDir(), "session.json"), "--verbose"}
	credentialPath := filepath.Join(t.TempDir(), "calendar.json")
	out, diagnostics, err := execute(t, "", append(base, confirmedArgs(t, base, "anniversaries", "token", "create", "--output", credentialPath)...)...)
	if err == nil || strings.Contains(out+diagnostics+err.Error(), secret) || !strings.Contains(out, `"outcome":"uncertain"`) || !strings.Contains(out, `"credential_saved":true`) {
		t.Fatal("token recovery leaked or lost its private file", out, diagnostics, err)
	}
	var receipt resource.Object
	if jsoninput.Decode([]byte(out), &receipt) != nil || receipt.Obj("details").Str("credential_output") != credentialPath {
		t.Fatal("private recovery path was lost", out)
	}
	data, err := os.ReadFile(credentialPath)
	if err != nil {
		t.Fatal("one-time credential was removed after failed readback", err)
	}
	var credential endpoint.CalendarCredential
	if jsoninput.DecodeStrict(data, &credential) != nil || credential.Token != secret || credential.Tree != "one" {
		t.Fatal("private bound credential was corrupted")
	}
	destination := filepath.Join(t.TempDir(), "calendar.ics")
	out, diagnostics, err = execute(t, "", append(base, "anniversaries", "export", "--token", "@"+credentialPath, "--output", destination)...)
	if err == nil || strings.Contains(out+diagnostics+err.Error(), secret) {
		t.Fatal("calendar error or timings exposed a query credential", out, diagnostics, err)
	}
	if _, err := os.Stat(destination); !os.IsNotExist(err) {
		t.Fatal("failed calendar download left a partial file", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if writes != 1 {
		t.Fatal("uncertain token creation automatically retried", writes)
	}
}

func TestExplicitAnniversaryDatesSurviveSkippedMidnight(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.Override("GET /api/events/{$}", func(w http.ResponseWriter, r *http.Request, _ http.HandlerFunc) {
		if got := r.URL.Query().Get("dates"); got != "*/11/4" {
			t.Errorf("dates query = %q, want */11/4", got)
		}
		w.Header().Set("X-Total-Count", "0")
		testcheck.Check(t).Result(fmt.Fprint(w, "[]"))
	})
	for _, flags := range [][]string{
		{"--on", "2018-11-04"},
		{"--day", "11-04", "--as-of", "2018-11-04"},
	} {
		args := append(slices.Clone(base), "anniversaries", "list", "--timezone", "America/Sao_Paulo")
		out, _, err := execute(t, "", append(args, flags...)...)
		var result resource.Object
		if err != nil || jsoninput.Decode([]byte(out), &result) != nil || result.Str("as_of") != "2018-11-04" {
			t.Fatalf("anniversaries list %v: want as_of 2018-11-04, got %s (%v)", flags, out, err)
		}
	}
}

func TestAnniversaryDateErrorsRemainUsageErrors(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	for _, mask := range []string{"*/2/30", "1900/2/29-1901/1/1"} {
		_, _, err := execute(t, "", "anniversaries", "list", "--dates", mask)
		var domain *fault.Error
		if ExitCode(err) != ExitUsage || !errors.As(err, &domain) || domain.Code != fault.InvalidInputCode {
			t.Fatalf("invalid anniversary date %q lost its usage classification: %v", mask, err)
		}
	}
}

func TestExplicitAnniversaryMonthErrorsHavePublicUsageClassification(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	for _, month := range []string{"0", "13", "-1"} {
		args := append(slices.Clone(base), "--error-format", "json", "anniversaries", "list", "--month", month)
		out, diagnostic, err := execute(t, "", args...)
		var report resource.Object
		if ExitCode(err) != ExitUsage || out != "" || jsoninput.Decode([]byte(diagnostic), &report) != nil || report.Obj("error").Str("code") != "invalid_input" {
			t.Fatal("invalid month lost its public error classification", month, err, out, diagnostic)
		}
	}
	if len(fake.Requests()) != 0 {
		t.Fatal("invalid anniversary month reached the server", fake.Requests())
	}
}

// savedCalendarCredential is the credential file anniversaries token create
// saves for user Alice on tree one of url.
func savedCalendarCredential(t *testing.T, url, token string) string {
	t.Helper()
	server, err := gramps.NormalizeURL(url)
	if err != nil {
		t.Fatal(err)
	}
	data, err := resource.Encode(endpoint.CalendarCredential{Version: 1, Server: server, Tree: "one", User: "Alice", Scope: "anniversaries_ics", Token: token})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// The feed is written byte for byte: no date filter, refolding or UID check.
func TestAnniversaryExportWritesTheNativeCalendarUnchanged(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	secret := "synthetic-calendar-secret"
	calendar := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VEVENT\r\nUID:e1@one.anniversaries.gramps-web\r\nDTSTART;VALUE=DATE:19000229\r\nRRULE:FREQ=YEARLY\r\nSUMMARY:" + strings.Repeat("Ä", 100) + "\r\nEND:VEVENT\r\nBEGIN:VEVENT\r\nUID:e2@one.anniversaries.gramps-web\r\nDTSTART;VALUE=DATE:19701010\r\nRRULE:FREQ=YEARLY\r\nSUMMARY:Birth of Example\\, Alex\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
	server := httptest.NewServer(grampsfake.Handler(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/users/-/":
			w.Header().Set("Content-Type", "application/json")
			testcheck.Check(t).Result(fmt.Fprint(w, `{"name":"Alice","tree":"one"}`))
		case "/api/anniversaries.ics":
			if query := r.URL.Query(); query.Get("token") != secret || query.Get("event_types") != "Birth" || query.Get("generation_depth") != "4" || len(query) != 3 {
				t.Error("native feed query changed", query)
			}
			w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
			testcheck.Check(t).Result(fmt.Fprint(w, calendar))
		default:
			t.Errorf("unexpected calendar request %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	setEnv(t, "GRAMPS_TOKEN", "opaque")
	base := []string{"--url", server.URL, "--config", filepath.Join(t.TempDir(), "session.json")}
	destination := filepath.Join(t.TempDir(), "calendar.ics")
	out, _, err := execute(t, savedCalendarCredential(t, server.URL, secret), append(base, "anniversaries", "export", "--token", "@-", "--type", "Birth", "--output", destination)...)
	var result resource.Object
	if err != nil || jsoninput.Decode([]byte(out), &result) != nil || len(result) != 4 || result.Str("bytes") != fmt.Sprint(len(calendar)) || result.Str("mime") != "text/calendar" || result.Str("tree") != "one" || result.Str("output") != destination {
		t.Fatal("calendar export result changed", out, err)
	}
	data, err := os.ReadFile(destination)
	if err != nil || string(data) != calendar {
		t.Fatal("native calendar bytes were not written unchanged", err)
	}
}

// Only a saved credential records its feed's tree, so raw tokens are refused.
func TestAnniversaryExportRefusesRawTokensBeforeAnyRequest(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	_, _, err := execute(t, "synthetic-token\n", append(slices.Clone(base), "anniversaries", "export", "--token", "@-", "--output", "-")...)
	if ExitCode(err) != ExitUsage || !strings.Contains(err.Error(), "raw calendar tokens are refused") || strings.Contains(err.Error(), "synthetic-token") {
		t.Fatal("raw calendar token was not refused as invalid input", err)
	}
	if len(fake.Requests()) != 0 {
		t.Fatal("raw calendar token reached the server", fake.Requests())
	}
}

func TestAnniversaryGenerationsAreCheckedByTheServer(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	secret := "synthetic-calendar-secret"
	server := httptest.NewServer(grampsfake.Handler(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/users/-/":
			testcheck.Check(t).Result(fmt.Fprint(w, `{"name":"Alice","tree":"one"}`))
		case "/api/anniversaries.ics":
			if r.URL.Query().Get("generation_depth") != "12" {
				t.Error("generations not sent", r.URL.Query())
			}
			w.WriteHeader(422)
			testcheck.Check(t).Result(fmt.Fprintf(w, `{"error":{"code":422,"message":"query: generation_depth: Must be greater than or equal to 1 and less than or equal to 9., token: %[1]s","messages":{"query":{"generation_depth":["Must be greater than or equal to 1 and less than or equal to 9."],"token":["%[1]s"]}}}}`, secret))
		default:
			t.Errorf("unexpected calendar request %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	setEnv(t, "GRAMPS_TOKEN", "opaque")
	base := []string{"--url", server.URL, "--config", filepath.Join(t.TempDir(), "session.json")}
	_, _, err := execute(t, savedCalendarCredential(t, server.URL, secret), append(base, "anniversaries", "export", "--token", "@-", "--generations", "12", "--output", filepath.Join(t.TempDir(), "calendar.ics"))...)
	if ExitCode(err) != ExitUsage || strings.Contains(err.Error(), secret) || !strings.Contains(err.Error(), "--generations: ") || !strings.Contains(err.Error(), "query.generation_depth: Must be greater than or equal to 1 and less than or equal to 9.") {
		t.Fatal("server range check lost its field, flag or classification, or leaked the credential", err)
	}
}

// An empty output is invalid input, refused before any request.
func TestAnniversaryExportRefusesAnEmptyOutputBeforeAnyRequest(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	_, _, err := execute(t, savedCalendarCredential(t, base[1], "synthetic-token"), append(slices.Clone(base), "anniversaries", "export", "--token", "@-", "--output", "")...)
	if ExitCode(err) != ExitUsage || err.Error() != "output is required" {
		t.Fatal("empty anniversary output lost its usage classification", err)
	}
	if len(fake.Requests()) != 0 {
		t.Fatal("empty anniversary output reached the server", fake.Requests())
	}
}

func TestAnniversaryExportSendsFeedOptionsOnlyWhenSet(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	secret := "synthetic-calendar-secret"
	var seen url.Values
	server := httptest.NewServer(grampsfake.Handler(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/users/-/":
			w.Header().Set("Content-Type", "application/json")
			testcheck.Check(t).Result(fmt.Fprint(w, `{"name":"Alice","tree":"one"}`))
		case "/api/anniversaries.ics":
			seen = r.URL.Query()
			w.Header().Set("Content-Type", "text/calendar")
			testcheck.Check(t).Result(fmt.Fprint(w, "BEGIN:VCALENDAR\r\nEND:VCALENDAR\r\n"))
		default:
			t.Errorf("unexpected calendar request %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	setEnv(t, "GRAMPS_TOKEN", "opaque")
	base := []string{"--url", server.URL, "--config", filepath.Join(t.TempDir(), "session.json")}
	export := func(args ...string) error {
		args = append(append(slices.Clone(base), "anniversaries", "export", "--token", "@-", "--output", filepath.Join(t.TempDir(), "calendar.ics")), args...)
		_, _, err := execute(t, savedCalendarCredential(t, server.URL, secret), args...)
		return err
	}
	if err := export(); err != nil || len(seen) != 2 {
		t.Fatal("defaults sent more than the token and depth", seen, err)
	}
	rules := `{"rules":[{"name":"HasType","values":["Birth"]}]}`
	err := export("--include-deceased", "--all-roles", "--filter", "Births", "--person-filter", "Family", "--locale", "fr", "--date-format", "0")
	if err != nil || seen.Get("living_only") != "false" || seen.Get("primary_participants_only") != "false" || seen.Get("filter") != "Births" || seen.Get("person_filter") != "Family" || seen.Get("locale") != "fr" || seen.Get("date_format") != "0" || seen.Has("rules") || seen.Has("person_rules") {
		t.Fatal("feed options did not reach the request", seen, err)
	}
	if err := export("--rules", rules, "--person-rules", rules); err != nil || !strings.Contains(seen.Get("rules"), "HasType") || !strings.Contains(seen.Get("person_rules"), "HasType") || seen.Has("living_only") || seen.Has("filter") {
		t.Fatal("inline rules did not reach the request", seen, err)
	}
	if err := export("--filter", "Births", "--rules", rules); err == nil {
		t.Fatal("a saved filter and inline rules were both accepted")
	}
}

func TestCalendarTokenStatusText(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	const secret = "synthetic-calendar-token"
	fake.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		if r.URL.Path != "/api/"+endpoint.CalendarTokenPath {
			next(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		testcheck.Check(t).Result(fmt.Fprintf(w, `{"active":true,"token":%q}`, secret))
	})
	text, diag, err := executeText(t, "", append(base, "anniversaries", "token", "status")...)
	if err != nil || !strings.Contains(text, "Active:") || !strings.Contains(text, "true") || strings.Contains(text+diag, secret) {
		t.Fatalf("calendar status did not report only token metadata: %q %q %v", text, diag, err)
	}
}
