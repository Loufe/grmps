package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/lock"
	"github.com/Loufe/grmps/internal/write/native"
)

func serializedErrorReport(t *testing.T, err error) resource.Object {
	t.Helper()
	report, err := errorReport(err)
	if err != nil {
		t.Fatal(err)
	}
	return serializedObject(t, report)
}

func serializedObject(t *testing.T, input any) resource.Object {
	t.Helper()
	body, err := resource.Encode(input)
	if err != nil {
		t.Fatal(err)
	}
	var value resource.Object
	if err := jsoninput.Decode(body, &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func TestJSONDomainClassificationUsesTypesThroughWrapping(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		wrap func(error) error
		code string
	}{
		{fault.InvalidInput, "invalid_input"}, {fault.Ambiguous, "ambiguous"},
		{fault.StaleReview, "stale_review"}, {fault.PendingMutation, "pending_mutation"},
	} {
		cause := errors.New("wording deliberately mentions none of the categories")
		err := fmt.Errorf("workflow stopped: %w", tc.wrap(cause))
		wantExit := ExitConflict
		if tc.code == "invalid_input" {
			wantExit = ExitUsage
		}
		if report := serializedErrorReport(t, err); report.Obj("error").Str("code") != tc.code || !errors.Is(err, cause) || ExitCode(err) != wantExit {
			t.Fatal("wrapped domain error lost category, cause or exit behavior", report, err)
		}
	}
	if serializedErrorReport(t, errors.New("ambiguous stale pending invalid input")).Obj("error").Str("code") != "command" {
		t.Fatal("classification guessed from an untyped message")
	}
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded} {
		err := fault.PendingMutation(cause)
		if serializedErrorReport(t, err).Obj("error").Str("code") != "pending_mutation" || ExitCode(err) != ExitConflict || !errors.Is(err, cause) {
			t.Fatal("domain category and exit status disagree over a context cause", cause)
		}
	}
}

func TestDomainClassificationKeepsUncertainExecutionReceiptsAndPredicateExit(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "receipt.json")
	result := planmodel.Outcome{Outcome: "uncertain", Verified: false,
		Affected: []planmodel.Record{{Type: "person", Handle: "owner", Outcome: "uncertain"}}, Recovery: []string{"Recover the saved receipt without redispatch"}}
	cause := errors.New("inspect saved dispatch")
	execution := &write.OutcomeError{Err: fault.PendingMutation(cause), Result: result, Details: resource.Object{"receipt": path, "job_id": "native-job"}}
	outerTyped := fault.PendingMutation(&write.OutcomeError{Err: cause, Result: result, Details: execution.Details})
	expected := serializedObject(t, result)
	for _, err := range []error{fmt.Errorf("outer workflow: %w", execution), fmt.Errorf("outer workflow: %w", outerTyped)} {
		report := serializedErrorReport(t, err)
		if report.Obj("error").Str("code") != "pending_mutation" || report.Str("outcome") != "uncertain" || report["verified"] != false || report.Obj("details").Str("receipt") != path || report.Obj("details").Str("job_id") != "native-job" || !reflect.DeepEqual(report["affected"], expected["affected"]) || !reflect.DeepEqual(report["recovery"], expected["recovery"]) || !errors.Is(err, cause) || ExitCode(err) != ExitUncertain {
			t.Fatal("typed error discarded uncertain execution or recovery", report, err)
		}
	}
	predicate := &output.ExitStatusError{Code: 4}
	if ExitCode(fmt.Errorf("wrapped status: %w", predicate)) != 4 || ExitCode(nil) != 0 {
		t.Fatal("domain classification changed existing predicate exits")
	}
}

func TestFreshNativeReviewConflictHasTypedJSONFailureWithoutDispatch(t *testing.T) {
	t.Parallel()
	base, fixture, file := nativeImportServer(t)
	out, _, err := execute(t, "", append(base, "tree", "restore", file, "--target-tree", "one", "--dry-run")...)
	if err != nil {
		t.Fatal(err)
	}
	var review resource.Object
	if err := jsoninput.Decode([]byte(out), &review); err != nil {
		t.Fatal(err)
	}
	fixture.Mu.Lock()
	fixture.Changed = true
	fixture.Mu.Unlock()
	path := filepath.Join(t.TempDir(), "receipt.json")
	out, diagnostic, err := execute(t, "", append(base, "--error-format", "json", "tree", "restore", file, "--target-tree", "one", "--expect", review.Str("review_hash"), "--receipt", path)...)
	var report resource.Object
	var domain *fault.Error
	if out != "" || err == nil || jsoninput.Decode([]byte(diagnostic), &report) != nil || report.Obj("error").Str("code") != "stale_review" || !errors.As(err, &domain) {
		t.Fatal("native stale review lost domain category", out, diagnostic, err)
	}
	fixture.Mu.Lock()
	defer fixture.Mu.Unlock()
	if fixture.Dispatches != 0 {
		t.Fatal("stale review dispatched a mutation")
	}
}

func TestRealInputAmbiguityAndStaleSelectorsHaveJSONDomainCodes(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"first","gramps_id":"I1","urls":[{"path":"retained"}]}`)
	fake.SeedJSON(t, "people", `{"handle":"second","gramps_id":"I1"}`)
	stale, _ := resource.ItemSelector(resource.Object{"path": "old-reviewed-state"})
	for _, tc := range []struct {
		args []string
		code string
	}{
		{[]string{"people", "get", "I1"}, "ambiguous"},
		{[]string{"people", "edit-item", "handle:first", "--list", "urls", "--select", stale, "--set", "path=changed"}, "stale_review"},
		{[]string{"people", "add-item", "handle:first", "--list", "urls", "--set", "private=true"}, "invalid_input"},
		{[]string{"people", "query", "--where", "null"}, "invalid_input"},
		{[]string{"server-job", "wait", "native-job", "--max-wait", "0s"}, "invalid_input"},
		{[]string{"server-job", "wait", "native-job", "--poll-interval", "0s"}, "invalid_input"},
		{[]string{"people", "get"}, "invalid_input"},
		{[]string{"people", "list", "--limit", "bad"}, "invalid_input"},
		{[]string{"tree", "verify", "--options", "null"}, "invalid_input"},
		{[]string{"tree", "verify", "--options", "{} {}"}, "invalid_input"},
		{[]string{"tree", "verify", "--option", "no-equals"}, "invalid_input"},
		{[]string{"people", "query", "--input", "{} {}"}, "invalid_input"},
		{[]string{"media", "faces", "tag", "O1", "--person", "I1", "--input", "{"}, "invalid_input"},
		{[]string{"researcher", "edit", "--input", "{"}, "invalid_input"},
		{[]string{"reconcile", "prepare", "--input", "{", "--output", "unused-plan.json"}, "invalid_input"},
		{[]string{"report", "generate", "ancestor_report", "--options", "{"}, "invalid_input"},
		{[]string{"schema", "people", "--depth", "99"}, "invalid_input"},
		{[]string{"schema", "people", "--path", "unknown"}, "invalid_input"},
		{[]string{"names", "formats", "get", "first"}, "invalid_input"},
		{[]string{"people", "show", "handle:first", "--sections", "media"}, "invalid_input"},
		{[]string{"people", "add-item", "handle:first", "--set", "path=x"}, "invalid_input"},
		{[]string{"people", "add-item", "handle:first", "--list", "urls", "--set", "path=x", "--before", stale, "--after", stale}, "invalid_input"},
		{[]string{"people", "delete", "handle:second", "--expect", "not-a-hash"}, "invalid_input"},
		{[]string{"people", "merge", "handle:first", "handle:second", "--expect", "not-a-hash"}, "invalid_input"},
		{[]string{"people", "delete", "handle:second", "--expect", strings.Repeat("0", 64)}, "stale_review"},
		{[]string{"people", "merge", "handle:first", "handle:second", "--expect", strings.Repeat("0", 64)}, "stale_review"},
	} {
		start := len(fake.Requests())
		out, diagnostic, err := execute(t, "", append(append(base, "--error-format", "json"), tc.args...)...)
		var report resource.Object
		var domain *fault.Error
		if out != "" || err == nil || jsoninput.Decode([]byte(diagnostic), &report) != nil || report.Obj("error").Str("code") != tc.code || !errors.As(err, &domain) || len(mutations(fake.Requests()[start:])) != 0 {
			t.Fatal("real domain failure lost type or wrote", tc.args, out, diagnostic, err)
		}
		if slices.Contains(tc.args, "--expect") && tc.code == "stale_review" && !strings.HasSuffix(err.Error(), "; repeat the dry run and review its new hash") {
			t.Fatal("stale review lacks its recovery", tc.args, err)
		}
		if tc.code == "invalid_input" && len(fake.Requests()) != start {
			t.Fatal("invalid input read the server", tc.args, fake.Requests()[start:])
		}
	}
}

func TestJSONDomainErrorsHonorFormatBeforeEarlyParsingFailures(t *testing.T) {
	t.Parallel()
	for _, failure := range [][]string{{"no-such-command"}, {"people", "list", "--limit", "bad"}, {"people", "list", "--no-such-flag"}} {
		for _, args := range [][]string{append([]string{"--error-format", "json"}, failure...), append(append([]string{}, failure...), "--error-format=json")} {
			out, diagnostic, err := execute(t, "", args...)
			var report resource.Object
			if out != "" || err == nil || jsoninput.Decode([]byte(diagnostic), &report) != nil || report.Obj("error").Str("code") != "invalid_input" {
				t.Fatal("early parsing failure ignored JSON diagnostic format", args, out, diagnostic, err)
			}
		}
	}
	for _, formats := range [][]string{{"text", "json"}, {"json", "text"}} {
		args := []string{"--error-format", formats[0], "people", "list", "--limit", "bad", "--error-format", formats[1]}
		_, diagnostic, err := execute(t, "", args...)
		var report resource.Object
		jsonOutput := jsoninput.Decode([]byte(diagnostic), &report) == nil
		if err == nil || jsonOutput != (formats[1] == "json") {
			t.Fatal("partial flag parsing overwrote the final requested format", args, diagnostic, err)
		}
	}
}

func TestDiagnosticFormatScanRespectsFlagValuesAndSeparator(t *testing.T) {
	t.Parallel()
	root := New("test")
	api, _, err := root.Find([]string{"api", "POST", "people"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--data", "--error-format=json"}, "text"},
		{[]string{"-q", "--error-format=json"}, "text"},
		{[]string{"--", "--error-format=json"}, "text"},
		{[]string{"--error-format=json", "--error-format=text"}, "text"},
		{[]string{"--data", "{}", "--error-format", "json"}, "json"},
		{[]string{"-ve", "--error-format=json"}, "json"},
	} {
		if got := requestedErrorFormat(api, tc.args); got != tc.want || api.Flags().Changed("data") || api.Flags().Changed("query") {
			t.Fatal("diagnostic scan changed command flags or treated values as flags", tc.args, got)
		}
	}
}

func TestNativeOptionsKeepFilesystemCategory(t *testing.T) {
	t.Parallel()
	_, diagnostic, err := execute(t, "", "tree", "verify", "--options", "@"+filepath.Join(t.TempDir(), "absent.json"), "--error-format", "json")
	var report resource.Object
	if err == nil || jsoninput.Decode([]byte(diagnostic), &report) != nil || report.Obj("error").Str("code") != "filesystem" {
		t.Fatal("input typing obscured filesystem failure", diagnostic, err)
	}
}

func TestPendingFenceReturnsTypedFailureWithoutLosingRecoveryState(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	lockPath := testSharedWriteLockPath(t)
	fence := native.Fence{Version: 1, Server: base[1], Tree: "one", Operation: "import", ReviewHash: "review", Receipt: "saved-receipt.json", JobID: "native-job", State: native.FencePending}
	if err := native.SaveFence(lockPath, fence); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(lock.FencePath(lockPath))
	out, diagnostic, err := execute(t, "", append(base, "--error-format", "json", "sources", "create", "--title", "Never written")...)
	var report resource.Object
	var domain *fault.Error
	after, readErr := os.ReadFile(lock.FencePath(lockPath))
	if out != "" || err == nil || readErr != nil || jsoninput.Decode([]byte(diagnostic), &report) != nil || report.Obj("error").Str("code") != "pending_mutation" || !errors.As(err, &domain) || !reflect.DeepEqual(before, after) || len(mutations(fake.Requests())) != 0 {
		t.Fatal("pending mutation lost recovery fence or dispatched", out, diagnostic, err, readErr)
	}
}

func TestJSONOutputErrorKeepsSpecificRecovery(t *testing.T) {
	t.Parallel()
	specific := &outputError{Err: errors.New("broken pipe"), Result: &planmodel.Outcome{Outcome: "uncertain", Recovery: []string{"Never redispatch this job"}}}
	if recovery := serializedErrorReport(t, specific)["recovery"]; !reflect.DeepEqual(recovery, []any{"Never redispatch this job"}) {
		t.Fatal("specific recovery was replaced", recovery)
	}
	generic := &outputError{Err: errors.New("broken pipe"), Result: &planmodel.Outcome{Outcome: "updated"}}
	if recovery, _ := serializedErrorReport(t, generic)["recovery"].([]any); len(recovery) != 1 {
		t.Fatal("generic recovery missing", recovery)
	}
}
