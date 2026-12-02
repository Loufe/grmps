package write

import (
	"errors"
	"fmt"

	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
)

// Result carries a workflow payload separately from its execution receipt. Value is the command's document; with an outcome it prints under result. Record, when set, is the stored record --result record prints instead.
type Result struct {
	Value   output.Text
	Record  resource.Object
	Diff    []planmodel.RecordDiff
	Outcome planmodel.Outcome
}

// Execution includes stored records and the outcome even when execution fails.
type Execution struct {
	Effects []planmodel.RecordEffect
	Records []resource.Object
	Diff    []planmodel.RecordDiff
	Outcome planmodel.Outcome
}

func FailureOutcome(err error) planmodel.Outcome {
	var failure *OutcomeError
	if errors.As(err, &failure) {
		return failure.Result
	}
	return planmodel.Outcome{}
}

func Receipt(step Step, stored resource.Object, verified bool) planmodel.Record {
	if stored == nil {
		stored = step.After
	}
	status := planmodel.Updated
	if step.Before == nil {
		status = planmodel.Created
	}
	fields := []string{}
	for _, change := range resource.Changes(step.Before, step.After) {
		fields = append(fields, change.Str("field"))
	}
	return planmodel.Record{Type: step.Type.Singular, Handle: stored.Str("handle"),
		GrampsID: stored.Str("gramps_id"), Outcome: status, Verified: verified, Changed: fields}
}

// Unchanged reports a workflow that changed nothing.
func Unchanged() planmodel.Outcome {
	return planmodel.Outcome{Outcome: planmodel.Unchanged, Affected: []planmodel.Record{}, Verified: true}
}

// NoChange returns value with nothing to write.
func NoChange(value output.Text) Result {
	return Result{Value: value, Outcome: Unchanged(), Diff: []planmodel.RecordDiff{}}
}

// Written reports one verified write from its stored record.
func Written(step Step, stored resource.Object) planmodel.Outcome {
	return planmodel.Single(Receipt(step, stored, true))
}

// Unknown reports a write or a server side effect whose final state could not
// be verified. Callers supply a recovery instruction appropriate to the workflow.
func Unknown(kind resource.Type, record resource.Object, recovery string, err error) *OutcomeError {
	return &OutcomeError{Result: planmodel.Single(planmodel.Record{Type: kind.Singular, Handle: record.Str("handle"), GrampsID: record.Str("gramps_id"), Outcome: planmodel.Uncertain}, recovery), Err: err}
}

// Rejected reports a request the server refused before committing anything.
func Rejected(err error) *OutcomeError {
	return &OutcomeError{Result: planmodel.Outcome{Outcome: planmodel.Unchanged, Affected: []planmodel.Record{}}, Err: err}
}

// OutcomeError preserves the underlying HTTP/cancellation error and the known execution state so callers never have to infer whether to repeat a write. Diff is what the write established before it stopped. Details, when set, prints under details.
type OutcomeError struct {
	Result  planmodel.Outcome
	Diff    []planmodel.RecordDiff
	Details output.Text
	Err     error
}

func (e *OutcomeError) Error() string { return fmt.Sprintf("%s: %v", e.Result.Outcome, e.Err) }
func (e *OutcomeError) Unwrap() error { return e.Err }

type uncertainError struct {
	err    error
	record resource.Object
}

func (e *uncertainError) Error() string { return e.err.Error() }
func (e *uncertainError) Unwrap() error { return e.err }

func uncertain(err error, record resource.Object) error {
	return &uncertainError{err: err, record: record}
}

// MayHaveCommitted reports whether a failed write may have committed. An
// outcome the workflow already identified as uncertain or unchanged decides;
// otherwise a failed send carries the classification Send gave it. Any other
// error, such as an unusable response to an accepted dispatch, may have
// committed: a workflow that fails before sending returns Rejected.
func MayHaveCommitted(err error) bool {
	var failure *OutcomeError
	if errors.As(err, &failure) && (failure.Result.Outcome == planmodel.Uncertain || failure.Result.Outcome == planmodel.Unchanged) {
		return failure.Result.Outcome == planmodel.Uncertain
	}
	var sent *sendError
	return !errors.As(err, &sent) || sent.state == mayHaveCommitted
}

// failedExecution records a partial or uncertain outcome and recovery steps for
// every write from failed onward. It never retries a mutation.
func failedExecution(steps []Step, execution Execution, failed int, err error) (Execution, error) {
	result := execution.Outcome.Failed()
	var failure *OutcomeError
	if errors.As(err, &failure) {
		result.Recovery = append(result.Recovery, failure.Result.Recovery...)
		if failure.Result.Outcome == planmodel.Uncertain {
			result.Outcome = planmodel.Uncertain
		}
	}
	var unknown *uncertainError
	if errors.As(err, &unknown) {
		result.Outcome = planmodel.Uncertain
		complete := false
		result.DiffComplete = &complete
		receipt := Receipt(steps[failed], unknown.record, false)
		receipt.Outcome = planmodel.Uncertain
		result = result.Add(planmodel.Single(receipt))
	}
	for _, step := range steps[failed:] {
		result.Recovery = append(result.Recovery, "Inspect with "+output.Command(step.Type.Name+" get", nil, step.After.Str("handle"))+" before retrying")
	}
	result.Recovery = append(result.Recovery, "Inspect history list for related effects; no mutation is automatically retried")
	cause := err
	if failure != nil {
		cause = failure.Err
	}
	complete := execution.Diff != nil && (result.DiffComplete == nil || *result.DiffComplete)
	result.DiffComplete = &complete
	execution.Outcome = result
	return execution, &OutcomeError{Result: result, Diff: execution.Diff, Err: planError(steps, failed, cause)}
}

func ExecutionDiff(err error) []planmodel.RecordDiff {
	var failure *OutcomeError
	if errors.As(err, &failure) {
		return failure.Diff
	}
	return nil
}

func Diff(kind resource.Type, before, after resource.Object) planmodel.RecordDiff {
	record := after
	action := "updated"
	if before == nil {
		action = "created"
	}
	if after == nil {
		record = before
		action = "deleted"
	}
	return planmodel.RecordDiff{RecordRef: resource.RefOf(kind, record), Action: action, Changes: resource.Changes(before, after)}
}
