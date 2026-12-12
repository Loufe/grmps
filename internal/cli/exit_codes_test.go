package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/write"
	"github.com/spf13/cobra"
)

func TestErrorCodesAndExitStatusesShareOneClassification(t *testing.T) {
	t.Parallel()
	cause := errors.New("cause")
	unauthorized := &gramps.APIError{StatusCode: http.StatusUnauthorized}
	lockWait := fault.Conflict(fmt.Errorf("waited 1s for another grmps write: %w", context.DeadlineExceeded))
	for _, tc := range []struct {
		name string
		err  error
		code string
		exit int
	}{
		{"ordinary failure", cause, "command", ExitFailure},
		{"usage", fault.InvalidInput(cause), "invalid_input", ExitUsage},
		{"stale", fault.StaleReview(cause), "stale_review", ExitConflict},
		{"ambiguous", fault.Ambiguous(cause), "ambiguous", ExitConflict},
		{"busy", fault.Conflict(cause), "conflict", ExitConflict},
		{"pending", fault.PendingMutation(cause), "pending_mutation", ExitConflict},
		{"lock wait", lockWait, "conflict", ExitConflict},
		{"canceled", context.Canceled, "canceled", ExitFailure},
		{"deadline", context.DeadlineExceeded, "timeout", ExitFailure},
		{"filesystem", &os.PathError{Op: "stat", Path: "absent", Err: os.ErrPermission}, "filesystem", ExitFailure},
		{"non-regular input", fileinput.ErrNotRegular, "invalid_input", ExitUsage},
		{"missing session", &gramps.SessionError{Message: "missing"}, "unauthenticated", ExitAuthentication},
		{"missing permission", &gramps.PermissionError{Message: "missing"}, "forbidden", ExitAuthentication},
		{"unauthorized", unauthorized, "unauthenticated", ExitAuthentication},
		{"forbidden", &gramps.APIError{StatusCode: http.StatusForbidden}, "forbidden", ExitAuthentication},
		{"network policy", &gramps.APIError{StatusCode: http.StatusForbidden, Message: "Sandbox policy blocks access"}, "network_policy", ExitFailure},
		{"not found", &gramps.APIError{StatusCode: http.StatusNotFound}, "not_found", ExitFailure},
		{"http conflict", &gramps.APIError{StatusCode: http.StatusConflict}, "conflict", ExitConflict},
		{"http precondition", &gramps.APIError{StatusCode: http.StatusPreconditionFailed}, "conflict", ExitConflict},
		{"http bad request", &gramps.APIError{StatusCode: http.StatusBadRequest}, "invalid_input", ExitUsage},
		{"http validation", &gramps.APIError{StatusCode: http.StatusUnprocessableEntity}, "invalid_input", ExitUsage},
		{"http server", &gramps.APIError{StatusCode: http.StatusBadGateway}, "server", ExitFailure},
		{"other http", &gramps.APIError{StatusCode: http.StatusTooManyRequests}, "http", ExitFailure},
		{"output", &outputError{Err: cause}, "output", ExitFailure},
		{"partial before auth failure", &write.OutcomeError{Result: planmodel.Outcome{Outcome: "partial"}, Err: unauthorized}, "unauthenticated", ExitUncertain},
		{"uncertain before stale review", fault.StaleReview(&write.OutcomeError{Result: planmodel.Outcome{Outcome: "uncertain"}, Err: cause}), "stale_review", ExitUncertain},
		{"output after uncertain write", &outputError{Result: &planmodel.Outcome{Outcome: "uncertain"}, Err: &output.ExitStatusError{Code: 4}}, "jq_status", ExitUncertain},
		{"predicate after completed write", &outputError{Result: &planmodel.Outcome{Outcome: "created"}, Err: &output.ExitStatusError{Code: 4}}, "jq_status", 4},
		{"predicate false", &output.ExitStatusError{Code: 1}, "jq_status", 1},
		{"predicate empty", &output.ExitStatusError{Code: 4}, "jq_status", 4},
		{"interrupted", &interruptedError{err: context.Canceled, cause: ErrInterrupted}, "canceled", ExitInterrupted},
		{"interrupted usage", &interruptedError{err: fault.InvalidInput(cause), cause: ErrInterrupted}, "invalid_input", ExitInterrupted},
		{"interrupted uncertain write", &interruptedError{err: &write.OutcomeError{Result: planmodel.Outcome{Outcome: "uncertain"}, Err: context.Canceled}, cause: ErrInterrupted}, "canceled", ExitUncertain},
		{"failure under jq exit status", &statusCommandError{cause}, "command", ExitStatusFailure},
		{"usage under jq exit status", &statusCommandError{fault.InvalidInput(cause)}, "invalid_input", ExitUsage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := fmt.Errorf("outer: %w", tc.err)
			if got := ExitCode(err); got != tc.exit {
				t.Fatalf("exit=%d; want %d: %v", got, tc.exit, err)
			}
			if got := serializedErrorReport(t, err).Obj("error").Str("code"); got != tc.code {
				t.Fatalf("code=%q; want %q: %v", got, tc.code, err)
			}
		})
	}
	if ExitCode(nil) != 0 {
		t.Fatal("success has a failure exit")
	}
}

func TestRealUsageAndMissingSessionExitCodes(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	for _, tc := range []struct {
		args []string
		code int
	}{
		{[]string{"no-such-command"}, ExitUsage},
		{[]string{"people", "lst"}, ExitUsage},
		{[]string{"media", "nonexistent", "--help"}, ExitUsage},
		{[]string{"--format", "json", "people", "lst"}, ExitUsage},
		{[]string{"help", "people", "lst"}, ExitUsage},
		{[]string{"help", "nosuch"}, ExitUsage},
		{[]string{"completion", "bsh"}, ExitUsage},
		{[]string{"people", "list", "--limt", "1"}, ExitUsage},
		{[]string{"people"}, 0},
		{[]string{"people", "--help"}, 0},
		{[]string{"people", "help"}, 0},
		{[]string{"help", "people"}, 0},
		{[]string{"help", "writes"}, 0},
		{[]string{"people", "get"}, ExitUsage},
		{[]string{"auth", "import-token"}, ExitUsage},
		{[]string{"--url", "http://127.0.0.1:1", "people", "get", "I1"}, ExitAuthentication},
	} {
		_, _, err := execute(t, "", tc.args...)
		if ExitCode(err) != tc.code {
			t.Fatal(tc.args, ExitCode(err), err)
		}
	}
}

func TestRejectedPasswordLoginKeepsAuthenticationExitAndRedactsSecret(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	secret := "synthetic-login-secret"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		testcheck.Check(t).Result(fmt.Fprintf(w, `{"message":%q}`, secret))
	}))
	defer server.Close()
	out, diagnostic, err := execute(t, secret+"\n", "--error-format", "json", "auth", "login", "--url", server.URL, "--username", "Test", "--password", "@-")
	if ExitCode(err) != ExitAuthentication || strings.Contains(out+diagnostic+fmt.Sprint(err), secret) {
		t.Fatal("authentication failed without safe category", out, diagnostic, err)
	}
	for _, status := range []int{http.StatusForbidden, http.StatusConflict} {
		failure := endpoint.AdminCapabilityError(&gramps.APIError{StatusCode: status, Message: secret})
		want := ExitConflict
		if status == http.StatusForbidden {
			want = ExitAuthentication
		}
		if ExitCode(failure) != want || strings.Contains(failure.Error(), secret) {
			t.Fatal("admin redaction lost status or leaked secret", failure)
		}
	}
}

func TestJQExitStatusSeparatesCommandFailuresFromPredicates(t *testing.T) {
	t.Parallel()
	_, base := recordServer(t)
	for _, tc := range []struct {
		args []string
		code int
	}{
		{[]string{"notes", "list", "--jq", "length < 0", "-e"}, 1},
		{[]string{"notes", "list", "--jq", "empty", "-e"}, 4},
		{[]string{"notes", "list", "--jq", "error(\"synthetic\")", "-e"}, ExitStatusFailure},
		{[]string{"notes", "get", "N404", "--jq", ".", "-e"}, ExitStatusFailure},
		{[]string{"notes", "list", "--jq", "error(\"synthetic\")"}, ExitFailure},
	} {
		_, _, err := execute(t, "", append(base, tc.args...)...)
		if ExitCode(err) != tc.code {
			t.Fatalf("%v: exit=%d; want %d: %v", tc.args, ExitCode(err), tc.code, err)
		}
	}
}

type interruptedOutput struct{ cancel context.CancelCauseFunc }

func (o interruptedOutput) Write(data []byte) (int, error) {
	o.cancel(ErrInterrupted)
	return closedStdoutReader{}.Write(data)
}

func TestSignalCancellationExitsInterrupted(t *testing.T) {
	t.Parallel()
	_, base := recordServer(t)
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(fmt.Errorf("%w: interrupt", ErrInterrupted))
	var diagnostic bytes.Buffer
	err := Run(ctx, "test", append(base, "notes", "list"), Streams{In: strings.NewReader(""), Out: &bytes.Buffer{}, Err: &diagnostic}, environment(t))
	if ExitCode(err) != ExitInterrupted || !errors.Is(err, context.Canceled) || !strings.Contains(diagnostic.String(), "interrupted by signal: interrupt") {
		t.Fatalf("exit=%d: %v; %s", ExitCode(err), err, diagnostic.String())
	}
	ctx, cancel = context.WithCancelCause(t.Context())
	defer cancel(nil)
	diagnostic.Reset()
	err = Run(ctx, "test", append(base, "notes", "list"), Streams{Out: interruptedOutput{cancel}, Err: &diagnostic}, environment(t))
	if ExitCode(err) != ExitInterrupted || !strings.Contains(diagnostic.String(), "interrupted by signal") {
		t.Fatalf("closed stdout hid interruption: exit=%d: %v; %s", ExitCode(err), err, diagnostic.String())
	}
	plain, stop := context.WithCancel(context.Background())
	stop()
	if err := Run(plain, "test", append(base, "notes", "list"), Streams{In: strings.NewReader(""), Out: &bytes.Buffer{}, Err: &bytes.Buffer{}}, environment(t)); ExitCode(err) != ExitFailure {
		t.Fatalf("plain cancellation exit=%d: %v", ExitCode(err), err)
	}
}

func TestUnknownSubcommandSuggestsTheNearestOne(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	for _, args := range [][]string{{"people", "lst"}, {"help", "people", "lst"}} {
		_, diagnostic, err := execute(t, "", args...)
		if !strings.Contains(fmt.Sprint(err), `unknown command "lst" for "grmps people"; did you mean `) {
			t.Fatal(args, err, diagnostic)
		}
	}
}

func TestRunnableCommandsDeclareTheirArguments(t *testing.T) {
	t.Parallel()
	var walk func(*cobra.Command)
	walk = func(cmd *cobra.Command) {
		if cmd.Runnable() && cmd.Args == nil {
			t.Error(cmd.CommandPath(), "accepts any arguments")
		}
		for _, child := range cmd.Commands() {
			walk(child)
		}
	}
	walk(New("test"))
}

func TestUnknownFlagPointsToCommandHelp(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	_, _, err := execute(t, "", "people", "list", "--limt", "1")
	if !strings.HasSuffix(fmt.Sprint(err), "unknown flag: --limt; see grmps people list --help") {
		t.Fatal(err)
	}
}
