package native

import (
	"context"
	"fmt"
	"net/url"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/job"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/write"
)

type UndoOptions struct {
	ID            string
	DryRun, Force bool
	// Stored previews the transaction as stored, reference rows included.
	Stored bool
	Job    job.NativeOptions
}

func (options *UndoOptions) Validate() error {
	if err := endpoint.ValidateTransactionID(options.ID); err != nil {
		return fault.InvalidInput(err)
	}
	return options.Job.Validate()
}

// Undo reverses one history transaction through the server's undo endpoint
// (gramps-web-api v3.26.1 api/resources/history.py:414-465). The dry run shows the
// transaction and the server's conflict check. Applying always runs as a
// server job (run_task); without --force the job refuses a record changed
// since the transaction. The job result is the committed transaction.
func Undo(ctx context.Context, runtime write.Runtime, options UndoOptions) (write.Result, error) {
	if err := options.Validate(); err != nil {
		return write.Result{}, err
	}
	path := "transactions/history/" + options.ID
	if options.DryRun {
		transaction, err := runtime.Client().Get(ctx, path, url.Values{"old": {"true"}, "new": {"true"}})
		if err != nil {
			return write.Result{}, err
		}
		check, err := runtime.Client().Get(ctx, path+"/undo", nil)
		if err != nil {
			return write.Result{}, err
		}
		preview := UndoPreview{PreviewHead: write.PreviewHead{DryRun: true}}
		if preview.Transaction, err = undoResponse("transaction", transaction.Body); err != nil {
			return write.Result{}, err
		}
		if !options.Stored {
			preview.Transaction = resource.RecordChanges(preview.Transaction)
		}
		if preview.Check, err = undoResponse("check", check.Body); err != nil {
			return write.Result{}, err
		}
		return write.Result{Value: preview}, nil
	}
	session, err := runtime.Acquire(ctx)
	if err != nil {
		return write.Result{}, err
	}
	defer session.Close()
	if err := session.Active(); err != nil {
		return write.Result{}, err
	}
	query := url.Values{"force": {fmt.Sprint(options.Force)}, "message": {"Undo transaction " + options.ID}}
	value, err := job.NativeOperation(ctx, session.Client(), session.Sender(write.Exempt(write.Undo)), path+"/undo", query, options.Job, false)
	return undoResult(options.ID, value, err)
}

// UndoPreview is an undo dry run: the transaction as the server records it and the server's conflict check.
type UndoPreview struct {
	write.PreviewHead
	Transaction resource.Object `json:"transaction"`
	Check       resource.Object `json:"check"`
}

func undoResponse(name string, body []byte) (resource.Object, error) {
	var decoded resource.Object
	if err := jsoninput.DecodeStrict(body, &decoded); err != nil {
		return nil, fmt.Errorf("invalid undo %s response: %w", name, err)
	}
	return decoded, nil
}

// UndoResult reports an undo: the transaction, the server job once one is named and whether the undo finished.
type UndoResult struct {
	TransactionID string `json:"transaction_id"`
	JobID         string `json:"job_id,omitempty"`
	State         string `json:"state,omitempty"`
	Undone        bool   `json:"undone,omitempty"`
}

// undoResult reports a finished undo from its transaction, a job left
// running, or a dispatch whose outcome is unknown.
func undoResult(id string, value *job.OperationResult, err error) (write.Result, error) {
	if value == nil {
		value = &job.OperationResult{}
	}
	details := UndoResult{TransactionID: id}
	jobID := value.JobID
	recovery := "Inspect history list before repeating the undo"
	if jobID != "" {
		details.JobID, details.State = jobID, string(value.State)
		recovery = "Observe the job with server-job wait " + jobID + " before repeating the undo"
	}
	if err != nil {
		// Once the server has named a job the undo was accepted, so only the
		// job's own failure shows it was not applied; a failure observing the
		// job, or a job the server abandoned, says nothing about it.
		if (value.State == job.Failure || value.State == job.Revoked) && !value.Lost || jobID == "" && !write.MayHaveCommitted(err) {
			return write.Result{}, fmt.Errorf("undo of transaction %s was not applied: %w", id, err)
		}
		return write.Result{}, &write.OutcomeError{Result: planmodel.Outcome{Outcome: planmodel.Uncertain, Affected: []planmodel.Record{}, Recovery: []string{recovery}}, Details: details, Err: err}
	}
	if !value.Complete {
		return write.Result{Value: details, Outcome: planmodel.Outcome{Outcome: planmodel.Started, Affected: []planmodel.Record{}, Recovery: []string{recovery}}}, nil
	}
	body, err := resource.Encode(value.Result)
	var effects []planmodel.RecordEffect
	if err == nil {
		effects, err = write.TransactionEffects(body)
	}
	if err != nil {
		return write.Result{}, &write.OutcomeError{Result: planmodel.Outcome{Outcome: planmodel.Uncertain, Affected: []planmodel.Record{}, Recovery: []string{"Inspect history list; the undo finished without a usable transaction"}}, Details: details, Err: err}
	}
	outcome, diff := write.EffectResults(effects)
	complete := true
	outcome.DiffComplete = &complete
	details.Undone = true
	return write.Result{Value: details, Outcome: outcome, Diff: diff}, nil
}
