package cli

import (
	"bufio"
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/observe"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestVerboseReportsRequestsAndCacheWithoutChangingResults(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"PRIVATE RECORD TEXT","reporef_list":[{"ref":"r1","call_number":"PRIVATE LOCATOR","media_type":"Book"}]}`)
	server.SeedJSON(t, "repositories", `{"handle":"r1","gramps_id":"R1","name":"PRIVATE REPOSITORY","urls":[],"address_list":[]}`)
	args := append(slices.Clone(base), "sources", "show", "S1")
	plain, notices, err := execute(t, "", args...)
	if err != nil || notices != "" {
		t.Fatalf("default diagnostics changed: %s, %v", notices, err)
	}
	start := len(server.Requests())
	verbose, notices, err := execute(t, "", append(args, "--verbose")...)
	if err != nil || verbose != plain || !strings.Contains(notices, "Requests: 2;") || !strings.Contains(notices, "cache_hit repositories") || !strings.Contains(notices, "cache_miss sources") || len(server.Requests()[start:]) != 2 {
		t.Fatalf("verbose changed reads or omitted metrics: %s, %s, %v", verbose, notices, err)
	}
	for _, secret := range []string{"PRIVATE RECORD TEXT", "PRIVATE LOCATOR", "PRIVATE REPOSITORY", "gramps_id=S1", "Authorization"} {
		if strings.Contains(notices, secret) {
			t.Fatal("verbose leaked bodies, headers or query values", notices)
		}
	}
}

func TestProgressShowsStoredStepsWithoutRequestTrace(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","note_list":[]}`)
	out, notices, err := execute(t, "", append(base, "notes", "create", "--text", "PRIVATE TRANSCRIPT", "--to", "person:I1", "--progress")...)
	if err != nil || !strings.Contains(out, `"outcome":"created"`) || !strings.Contains(notices, "Step 1/2:") || !strings.Contains(notices, "Step 2/2 stored") || strings.Contains(notices, "GET /api/") || strings.Contains(notices, "Requests:") || strings.Contains(notices, "PRIVATE TRANSCRIPT") {
		t.Fatalf("incorrect progress output: %s, %s, %v", out, notices, err)
	}
}

func TestJSONDiagnosticsAndFinalErrorAreSeparateObjects(t *testing.T) {
	t.Parallel()
	_, base := recordServer(t)
	out, notices, err := execute(t, "", append(base, "sources", "get", "Missing", "--verbose", "--error-format", "json")...)
	if err == nil || out != "" {
		t.Fatalf("missing record succeeded: %s, %v", out, err)
	}
	scanner := bufio.NewScanner(strings.NewReader(notices))
	requests, stats, failures := 0, 0, 0
	for scanner.Scan() {
		var line resource.Object
		if err := jsoninput.Decode(scanner.Bytes(), &line); err != nil {
			t.Fatalf("stderr contains a non-JSON line: %s", scanner.Text())
		}
		switch line.Str("diagnostic") {
		case "request":
			requests++
		case "stats":
			stats++
			if line.Str("requests") != "3" {
				t.Fatal("request summary disagrees with the version read and ID/handle reads", line)
			}
		}
		if line.Obj("error") != nil {
			if line.Obj("error").Str("code") != "not_found" {
				t.Fatal("record lookup discarded its HTTP cause", line)
			}
			failures++
		}
	}
	if scanner.Err() != nil || requests != 3 || stats != 1 || failures != 1 {
		t.Fatalf("missing diagnostic or duplicated final error: %s", notices)
	}
}

func TestReconciliationProgressUsesOverallPlanAndSavedCompletion(t *testing.T) {
	t.Parallel()
	_, base := recordServer(t)
	plan := filepath.Join(t.TempDir(), "plan.json")
	input := `{"operations":[{"type":"source","key":"register","input":{"title":"Register"}},{"type":"citation","input":{"source_handle":"$register","page":"Entry 42"}}]}`
	if _, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", plan)...); err != nil {
		t.Fatal(err)
	}
	out, notices, err := execute(t, "", append(base, "reconcile", "apply", plan, "--progress", "--timings")...)
	if err != nil || !strings.Contains(out, `"completed":2`) || !strings.Contains(notices, "Reconciliation 1-2/2:") || !strings.Contains(notices, "Reconciliation 2/2 stored and saved") || strings.Contains(notices, "Step 1/1") || !strings.Contains(notices, `"diagnostic":"timings"`) {
		t.Fatalf("progress did not track the resumable plan: %s, %s, %v", out, notices, err)
	}
}

func TestReconciliationDiagnosticsIncludeSafeRequestAndAggregatedPhaseTimes(t *testing.T) {
	t.Parallel()
	_, base := recordServer(t)
	path := filepath.Join(t.TempDir(), "plan.json")
	input := `{"operations":[{"type":"source","input":{"title":"PRIVATE_PHASE_TEXT"}}]}`
	if _, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", path)...); err != nil {
		t.Fatal(err)
	}
	_, notices, err := execute(t, "", append(base, "reconcile", "apply", path, "--verbose", "--error-format", "json")...)
	if err != nil || strings.Contains(notices, "PRIVATE_PHASE_TEXT") {
		t.Fatal("diagnostics exposed bodies or apply failed", notices, err)
	}
	scanner := bufio.NewScanner(strings.NewReader(notices))
	requests, stats := 0, 0
	for scanner.Scan() {
		var line resource.Object
		if err := jsoninput.Decode(scanner.Bytes(), &line); err != nil {
			t.Fatal(err)
		}
		switch line.Str("diagnostic") {
		case "request":
			requests++
			start, err := time.Parse(time.RFC3339Nano, line.Str("started_at"))
			if err != nil {
				t.Fatal("request omitted start time", line)
			}
			end, err := time.Parse(time.RFC3339Nano, line.Str("finished_at"))
			if err != nil || end.Before(start) || line.Str("timeout_ms") != "120000" || line.Str("phase") != "complete" || line["request_written"] != true {
				t.Fatal("request omitted timing/phase information", line)
			}
		case "stats":
			stats++
			phases := line.Obj("phase_timings")
			for _, phase := range []string{"preflight", "record_batch", "progress_save"} {
				if phases.Obj(phase).Str("calls") != "1" {
					t.Fatal("phase timings were incomplete", phases)
				}
			}
		}
	}
	if scanner.Err() != nil || requests == 0 || stats != 1 {
		t.Fatal("timings did not remain concise valid JSON", notices, scanner.Err())
	}
}

func TestVerboseCountsLoginAndKeepsJSONNoticesFreeOfSecrets(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	server := httptest.NewServer(grampsfake.Handler(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/api/token/" {
			t.Error("unexpected login request", r.Method, r.URL.Path)
		}
		testcheck.Check(t).Result(fmt.Fprint(w, `{"access_token":"ACCESS_SENTINEL","refresh_token":"REFRESH_SENTINEL"}`))
	}))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "session.json")
	out, notices, err := execute(t, "PASSWORD_SENTINEL\n", "--config", path, "--url", server.URL, "--verbose", "--error-format", "json", "auth", "login", "--username", "tester", "--password", "@-")
	if err != nil || out != "" {
		t.Fatal("login failed", err)
	}
	for _, secret := range []string{"ACCESS_SENTINEL", "REFRESH_SENTINEL", "PASSWORD_SENTINEL"} {
		if strings.Contains(notices, secret) {
			t.Fatal("login diagnostics exposed credentials")
		}
	}
	requests, summaries, completions := 0, 0, 0
	scanner := bufio.NewScanner(strings.NewReader(notices))
	for scanner.Scan() {
		var line resource.Object
		if err := jsoninput.Decode(scanner.Bytes(), &line); err != nil {
			t.Fatal("login emitted non-JSON diagnostics", scanner.Text())
		}
		switch line.Str("diagnostic") {
		case "request":
			requests++
			if (line.Str("path") != "/api/token/" && line.Str("path") != "/api/metadata/server/") || line.Str("status") != "200" {
				t.Fatal("incorrect login request metric", line)
			}
		case "stats":
			summaries++
			if line.Str("requests") != "2" {
				t.Fatal("login was omitted from request totals", line)
			}
		case "notice":
			completions++
		}
	}
	if scanner.Err() != nil || requests != 2 || summaries != 1 || completions != 1 {
		t.Fatal("missing login diagnostics", notices)
	}
}

func TestConciseProgressRetainsFinalCountsAndVerboseActivities(t *testing.T) {
	t.Parallel()
	for _, verbose := range []bool{false, true} {
		var buffer bytes.Buffer
		d := diagnostics{out: &buffer, progress: true, verbose: verbose, json: true}
		for i := 1; i <= 2000; i++ {
			d.event(observe.Event{Kind: "progress", Phase: "reference_checks", Current: i, Total: 2000, Message: "Checking reference"})
		}
		d.event(observe.Event{Kind: "progress", Phase: "reference_checks", Current: 2000, Total: 2000, Final: true, Message: "Checked references"})
		lines := strings.Split(strings.TrimSpace(buffer.String()), "\n")
		expected := 2
		if verbose {
			expected = 2001
		}
		if len(lines) != expected {
			t.Fatalf("verbose=%v: %d progress lines", verbose, len(lines))
		}
		var last resource.Object
		if err := jsoninput.Decode([]byte(lines[len(lines)-1]), &last); err != nil || last.Str("current") != "2000" || last.Str("total") != "2000" || last["final"] != true {
			t.Fatal("final counts lost", last, err)
		}
	}
}

func TestDefaultReconciliationBatchesAreBoundedAndRespectExplicitTimeout(t *testing.T) {
	t.Parallel()
	for _, timeout := range []string{"", "17s"} {
		fake, base := recordServer(t)
		operations := []resource.Object{}
		for i := range 23 {
			operations = append(operations, resource.Object{"type": "source", "input": resource.Object{"title": fmt.Sprintf("Register %d", i)}})
		}
		input, err := resource.Encode(resource.Object{"operations": operations})
		if err != nil {
			t.Fatal(err)
		}
		plan := filepath.Join(t.TempDir(), "plan.json")
		executeImport(t, base, "reconcile", "prepare", "--input", string(input), "--output", plan)
		start := len(fake.Requests())
		flags := []string{"reconcile", "apply", plan, "--verbose", "--error-format", "json"}
		if timeout != "" {
			flags = append(flags, "--timeout", timeout)
		}
		_, notices, err := execute(t, "", append(base, flags...)...)
		if err != nil {
			t.Fatal(err)
		}
		sizes := []int{}
		for _, r := range fake.Requests()[start:] {
			if r.Method == "POST" && r.Path == "/api/objects/" {
				var records []resource.Object
				if err := jsoninput.Decode(r.Body, &records); err != nil {
					t.Fatal(err)
				}
				sizes = append(sizes, len(records))
			}
		}
		if fmt.Sprint(sizes) != "[10 10 3]" || len(fake.Records(resource.Sources)) != 23 {
			t.Fatal("default batching skipped records or exceeded bounds", sizes)
		}
		expected := `"timeout_ms":120000`
		if timeout != "" {
			expected = `"timeout_ms":17000`
		}
		if !strings.Contains(notices, expected) {
			t.Fatal("apply timeout was lost", notices)
		}
		executeImport(t, base, "reconcile", "apply", plan)
		if len(fake.Records(resource.Sources)) != 23 {
			t.Fatal("resume duplicated completed batch")
		}
	}
}

func TestReconciliationTimingsReportCreationSubmissionsAndHTTP(t *testing.T) {
	t.Parallel()
	_, base := recordServer(t)
	path := filepath.Join(t.TempDir(), "private-plan.json")
	input := `{"operations":[{"type":"source","key":"register","input":{"title":"PRIVATE_TITLE"}},{"type":"citation","input":{"source_handle":"$register","page":"Entry 42"}},{"type":"source","input":{"title":"Another register"}}]}`
	if _, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", path)...); err != nil {
		t.Fatal(err)
	}
	out, notices, err := execute(t, "", append(base, "reconcile", "apply", path, "--batch-size", "2", "--timings")...)
	var report performanceReport
	if err != nil || !strings.Contains(out, `"completed":3`) || jsoninput.Decode([]byte(notices), &report) != nil {
		t.Fatal("expected a write result and one timing report", out, notices, err)
	}
	if report.Diagnostic != "timings" || report.Creations != (creationSubmissions{Groups: 2, Records: 3, Singletons: 1}) ||
		report.HTTPAttempts["record_creations"].Calls != 2 || report.HTTPAttempts["reads"].Calls == 0 ||
		report.PhaseTimings["preflight"].Calls != 1 {
		t.Fatal("timing report omitted creation, request or phase counts", notices)
	}
	attempts := 0
	for _, group := range report.HTTPAttempts {
		attempts += group.Calls
	}
	if attempts != report.Requests || strings.Contains(notices, "PRIVATE_TITLE") || strings.Contains(notices, path) {
		t.Fatal("timing report double-counted attempts or exposed inputs", notices)
	}
}
