package cli

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
	"github.com/spf13/cobra"
)

type Streams struct {
	In  io.Reader
	Out io.Writer
	Err io.Writer
}

// Run uses the same parsing, execution and final error reporting as the binary,
// reading settings only from env. New remains available for command discovery
// and generated documentation.
func Run(ctx context.Context, version string, args []string, streams Streams, env Environment) error {
	if env.TokenVersions == nil {
		env.TokenVersions = &gramps.VersionCache{}
	}
	a := &app{env: env}
	defer func() {
		if a.cancel != nil {
			a.cancel()
		}
	}()
	root := a.command(version)
	root.SetArgs(append([]string{}, args...))
	// Cobra command discovery failures happen before a handler or native read.
	command, rest, commandErr := root.Find(args)
	diagnosticFormat := requestedErrorFormat(command, args)
	if streams.In != nil {
		root.SetIn(streams.In)
	}
	root.SetOut(trackOutput(streams.Out))
	if streams.Err != nil {
		root.SetErr(streams.Err)
	}
	err := commandLookupError(command, rest)
	if err == nil && commandErr != nil && env.Scope.fixedTree() {
		err = invalidCommandLine(commandErr)
	} else if err == nil {
		var failed *cobra.Command
		failed, err = root.ExecuteContextC(context.WithValue(ctx, runScope{}, env.Scope))
		if err != nil && commandErr != nil {
			err = invalidCommandLine(err)
		}
		err = a.finishSave(err)
		command = failed
	}
	if a.reporter != nil {
		a.reporter.finish()
	}
	if err == nil {
		return nil
	}
	if cause := context.Cause(ctx); errors.Is(cause, ErrInterrupted) {
		err = &interruptedError{err: err, cause: cause}
	} else if !writeOutcome(err) {
		if predicateStatus(err) != nil {
			return err
		}
		if onlyClosedStdout(err) {
			return nil
		}
	}
	if a.jqExit {
		err = &statusCommandError{err}
	}
	err = withUsage(explain(err), command, env.Scope)
	if diagnosticFormat == "json" {
		if outErr := writeErrorReport(root.ErrOrStderr(), err); outErr != nil {
			return combineOutputErrors(err, fmt.Errorf("cannot output JSON error: %w", outErr))
		}
	} else {
		if _, outErr := fmt.Fprintln(root.ErrOrStderr(), "grmps:", err); outErr != nil {
			return combineOutputErrors(err, fmt.Errorf("cannot output error: %w", outErr))
		}
	}
	return err
}

func writeErrorReport(w io.Writer, err error) error {
	report, err := errorReport(err)
	if err != nil {
		return err
	}
	data, err := resource.Encode(report)
	if err != nil {
		return err
	}
	_, err = w.Write(data)
	return err
}

// ErrInterrupted is the cancellation cause for a terminating signal.
var ErrInterrupted = errors.New("interrupted by signal")

// interruptedError reports a command stopped by a signal, naming the signal.
type interruptedError struct{ err, cause error }

func (e *interruptedError) Error() string { return e.err.Error() + " (" + e.cause.Error() + ")" }
func (e *interruptedError) Unwrap() error { return e.err }

// statusCommandError marks a command failure under --jq-exit-status, which
// cannot share the exit code of a false or null predicate.
type statusCommandError struct{ err error }

func (e *statusCommandError) Error() string { return e.err.Error() }
func (e *statusCommandError) Unwrap() error { return e.err }

// stdoutPipeError marks a closed pipe reported by the standard output writer.
type stdoutPipeError struct{ error }

func (e stdoutPipeError) Unwrap() error { return e.error }

type trackedOutput struct{ io.Writer }

func (o trackedOutput) Write(data []byte) (int, error) {
	n, err := o.Writer.Write(data)
	if brokenPipe(err) {
		err = stdoutPipeError{err}
	}
	return n, err
}

// onlyClosedStdout allows a reader such as head to stop output early.
// A failure saving output or reporting its receipt still needs a diagnostic.
func onlyClosedStdout(err error) bool {
	var formatted *outputError
	if errors.As(err, &formatted) && formatted.saveFailure {
		return false
	}
	var joined interface{ Unwrap() []error }
	if errors.As(err, &joined) {
		causes := joined.Unwrap()
		for _, cause := range causes {
			if !onlyClosedStdout(cause) {
				return false
			}
		}
		return len(causes) > 0
	}
	var closed stdoutPipeError
	return errors.As(err, &closed)
}

// trackedFile keeps terminal detection on a wrapped file descriptor.
type trackedFile struct {
	trackedOutput
	fd uintptr
}

func (f trackedFile) Fd() uintptr { return f.fd }

func trackOutput(out io.Writer) io.Writer {
	if out == nil {
		out = os.Stdout
	}
	tracked := trackedOutput{Writer: out}
	if file, ok := out.(interface{ Fd() uintptr }); ok {
		return trackedFile{tracked, file.Fd()}
	}
	return tracked
}

// writeOutcome reports whether err carries a write outcome that must be shown.
func writeOutcome(err error) bool {
	var execution *write.OutcomeError
	var formatted *outputError
	return errors.As(err, &execution) || errors.As(err, &formatted) && formatted.Result != nil
}

func policyBlocked(err *gramps.APIError) bool {
	message := strings.ToLower(err.Message)
	return strings.Contains(message, "sandbox policy") || strings.Contains(message, "network policy blocks")
}

func explain(err error) error {
	var apiErr *gramps.APIError
	if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusForbidden {
		if policyBlocked(apiErr) {
			return fmt.Errorf("%w (network policy blocked access; account permissions were not checked)", err)
		}
		return fmt.Errorf("%w (request forbidden; check this account's permissions with auth status --check)", err)
	}
	return err
}

type outputError struct {
	Err         error
	Result      *planmodel.Outcome
	saveFailure bool
}

func (e *outputError) Error() string {
	if e.Result == nil {
		return fmt.Sprintf("output failed: %v", e.Err)
	}
	references := []string{}
	for _, record := range e.Result.Affected {
		ref := record.Type + ":" + record.GrampsID
		if record.GrampsID == "" {
			ref = record.Type + " handle " + record.Handle
		} else if record.Handle != "" {
			ref += " (handle " + record.Handle + ")"
		}
		references = append(references, ref)
	}
	affected := ""
	if len(references) > 0 {
		affected = "; affected: " + strings.Join(references, ", ")
	}
	recovery := "inspect affected records before repeating the command"
	if len(e.Result.Recovery) > 0 {
		recovery = strings.Join(e.Result.Recovery, "; ")
	}
	return fmt.Sprintf("write execution completed (outcome %s, verified=%t); output failed: %v%s; %s", e.Result.Outcome, e.Result.Verified, e.Err, affected, recovery)
}

func (e *outputError) Unwrap() error { return e.Err }

// outputFailures keeps both causes and selects the one that determines the
// error category. A jq predicate status applies only to successful commands.
type outputFailures struct{ primary, secondary error }

func (e *outputFailures) Error() string   { return e.primary.Error() + "\n" + e.secondary.Error() }
func (e *outputFailures) Unwrap() []error { return []error{e.primary, e.secondary} }

func combineOutputErrors(commandErr, outErr error) error {
	switch {
	case commandErr == nil:
		return outErr
	case outErr == nil:
		return commandErr
	case predicateStatus(commandErr) != nil:
		if !writeOutcome(commandErr) {
			return outErr
		}
		return &outputFailures{outErr, commandErr}
	case predicateStatus(outErr) != nil && !writeOutcome(outErr):
		return commandErr
	}
	return &outputFailures{commandErr, outErr}
}

func predicateStatus(err error) *output.ExitStatusError {
	var status *output.ExitStatusError
	var joined interface{ Unwrap() []error }
	var interrupted *interruptedError
	if errors.As(err, &status) && !errors.As(err, &joined) && !errors.As(err, &interrupted) {
		return status
	}
	return nil
}

// errorDocument is the JSON diagnostic for a failed command: the error, then any write's outcome, what it changed and the failure's details under details.
type errorDocument struct {
	Error errorDetail `json:"error"`
	*planmodel.Outcome
	ExecutionCompleted bool                   `json:"execution_completed,omitempty"`
	Diff               []planmodel.RecordDiff `json:"diff,omitzero"`
	Details            jsontext.Value         `json:"details,omitzero"`
}

type errorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Request any    `json:"request,omitempty"`
}

// failedRequest is a request that failed before the server answered: the request and why it failed.
type failedRequest struct {
	requestReport
	TransportError    string `json:"transport_error"`
	CancellationCause string `json:"cancellation_cause,omitempty"`
}

func errorReport(err error) (errorDocument, error) {
	code, _ := classify(err)
	report := errorDocument{Error: errorDetail{Code: code, Message: err.Error()}}
	var apiErr *gramps.APIError
	if errors.As(err, &apiErr) {
		report.Error.Request = resource.Object{"method": apiErr.Method, "path": apiErr.Path, "status": apiErr.StatusCode}
	}
	var requestErr *gramps.RequestError
	if errors.As(err, &requestErr) {
		request := failedRequest{requestReport: reportRequest(requestErr.Metric), TransportError: requestErr.TransportError()}
		if requestErr.ContextErr != nil {
			request.CancellationCause = requestErr.ContextErr.Error()
		}
		report.Error.Request = request
	}
	var execution *write.OutcomeError
	var formatted *outputError
	if errors.As(err, &execution) {
		report.Outcome, report.Diff = &execution.Result, execution.Diff
		var encodeErr error
		if report.Details, encodeErr = encodeDocument(execution.Details); encodeErr != nil {
			return report, encodeErr
		}
	} else if errors.As(err, &formatted) && formatted.Result != nil {
		outcome := *formatted.Result
		if len(outcome.Recovery) == 0 {
			outcome.Recovery = []string{"Inspect affected records before repeating the command; write execution already completed"}
		}
		report.Outcome, report.ExecutionCompleted = &outcome, true
	}
	return report, nil
}

// Exit codes 1 and 4 retain jq predicate semantics; command categories use
// separate codes so scripts can distinguish retryable conflicts and recovery.
// Under --jq-exit-status, other command failures use ExitStatusFailure so they
// cannot be mistaken for a false predicate.
const (
	ExitFailure        = 1
	ExitUsage          = 2
	ExitConflict       = 3
	ExitAuthentication = 5
	ExitUncertain      = 6
	ExitStatusFailure  = 7
	ExitInterrupted    = 130
)

func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	_, exit := classify(err)
	return exit
}

// classify derives the structured error code and the exit status from one
// decision, so the JSON report and the process status cannot disagree. The code
// names the failure; partial or uncertain writes, signal interruptions and
// command failures under --jq-exit-status then override only the exit status,
// as documented, because the report already carries the write outcome.
func classify(err error) (string, int) {
	code, exit := category(err)
	var execution *write.OutcomeError
	var formatted *outputError
	var interrupted *interruptedError
	var status *statusCommandError
	switch {
	case errors.As(err, &execution) && execution.Result.Incomplete(), errors.As(err, &formatted) && formatted.Result != nil && formatted.Result.Incomplete():
		return code, ExitUncertain
	case errors.As(err, &interrupted):
		return code, ExitInterrupted
	case exit == ExitFailure && code != "jq_status" && errors.As(err, &status):
		return code, ExitStatusFailure
	}
	return code, exit
}

func category(err error) (string, int) {
	var combined *outputFailures
	if errors.As(err, &combined) {
		return category(combined.primary)
	}
	if status := predicateStatus(err); status != nil {
		return "jq_status", status.Code
	}
	var domain *fault.Error
	var session *gramps.SessionError
	var permission *gramps.PermissionError
	var api *gramps.APIError
	var formatted *outputError
	var pathErr *os.PathError
	var network net.Error
	switch {
	case errors.As(err, &domain):
		if domain.Code == fault.InvalidInputCode {
			return string(domain.Code), ExitUsage
		}
		return string(domain.Code), ExitConflict
	case errors.As(err, &session):
		return "unauthenticated", ExitAuthentication
	case errors.As(err, &permission):
		return "forbidden", ExitAuthentication
	case errors.Is(err, fileinput.ErrNotRegular), errors.Is(err, fileinput.ErrTooLarge):
		return string(fault.InvalidInputCode), ExitUsage
	case errors.As(err, &api):
		return apiCategory(api)
	case errors.As(err, &formatted):
		return "output", ExitFailure
	case errors.Is(err, context.Canceled):
		return "canceled", ExitFailure
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout", ExitFailure
	case errors.As(err, &pathErr):
		return "filesystem", ExitFailure
	case errors.As(err, &network) && network.Timeout():
		return "timeout", ExitFailure
	case errors.As(err, &network):
		return "network", ExitFailure
	}
	return "command", ExitFailure
}

func apiCategory(api *gramps.APIError) (string, int) {
	switch {
	case policyBlocked(api):
		return "network_policy", ExitFailure
	case api.StatusCode == http.StatusUnauthorized:
		return "unauthenticated", ExitAuthentication
	case api.StatusCode == http.StatusForbidden:
		return "forbidden", ExitAuthentication
	case api.StatusCode == http.StatusNotFound:
		return "not_found", ExitFailure
	case api.StatusCode == http.StatusConflict, api.StatusCode == http.StatusPreconditionFailed:
		return string(fault.ConflictCode), ExitConflict
	case api.StatusCode == http.StatusBadRequest, api.StatusCode == http.StatusUnprocessableEntity:
		return string(fault.InvalidInputCode), ExitUsage
	case api.StatusCode >= 500:
		return "server", ExitFailure
	}
	return "http", ExitFailure
}

// encodeDocument encodes a failure's details. Nil, or a nil map, slice or pointer, is absent.
func encodeDocument(document any) (jsontext.Value, error) {
	data, err := resource.Encode(document)
	if err != nil {
		return nil, err
	}
	if data = bytes.TrimSpace(data); string(data) == "null" {
		return nil, nil
	}
	return data, nil
}
