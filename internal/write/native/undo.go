package native

import (
	"context"
	"fmt"
	"io"
	"net/url"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/job"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/output"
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

func (v UndoPreview) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line("Undo transaction")
	p.Indent(func(p *output.Layout) { p.Document(endpoint.Transaction{Object: v.Transaction}) })
	p.Fields(output.Field("Can undo without force", v.Check["can_undo_without_force"]), output.Field("Changes checked", v.Check["total_changes"]))
	conflicts := resource.List(v.Check["conflicts"])
	if len(conflicts) > 0 {
		ids := undoRecordIDs(v.Transaction)
		p.Section("Conflicts", len(conflicts), func(p *output.Layout) {
			for _, conflict := range conflicts {
				p.Line(conflict.Str("object_class"), ids[conflict.Str("handle")], undoConflictReason(conflict.Str("conflict_type")))
			}
		})
	}
	v.RenderText(p)
	return p.Err()
}

func undoRecordIDs(transaction resource.Object) map[string]string {
	ids := map[string]string{}
	for _, change := range resource.List(transaction["changes"]) {
		id := change.Obj("new_data").Str("gramps_id")
		if id == "" {
			id = change.Obj("old_data").Str("gramps_id")
		}
		if id != "" {
			ids[change.Str("obj_handle")] = id
		}
	}
	return ids
}

func undoConflictReason(reason string) string {
	switch reason {
	case "object_exists":
		return "a record with the same identity exists"
	case "object_changed":
		return "changed since this transaction"
	default:
		return "the server could not verify the record"
	}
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

func (r UndoResult) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line("Undo transaction", r.TransactionID)
	if r.JobID != "" {
		p.Document(job.Report{JobID: r.JobID, State: job.State(r.State), Complete: r.Undone})
	}
	p.Fields(output.Field("Undone", r.Undone))
	return p.Err()
}

// undoResult reports a finished undo from its transaction, a job left
// running, or a dispatch whose outcome is unknown.
func undoResult(id string, value *job.OperationResult, err error) (write.Result, error) {
	if value == nil {
		value = &job.OperationResult{}
	}
	details := UndoResult{TransactionID: id}
	jobID := value.JobID
	pending := planmodel.Outcome{Outcome: planmodel.Started, Affected: []planmodel.Record{}, Recovery: []string{"Inspect history list before repeating the undo"}}
	if jobID != "" {
		details.JobID, details.State = jobID, string(value.State)
		legacy := "Observe the job with server-job wait " + jobID + " before repeating the undo"
		pending.Recovery[0] = legacy
		pending.RecoveryText = planmodel.RecoveryText{Instruction: legacy, Display: "Observe the job with " + job.WaitCommand(jobID) + " before repeating the undo"}
	}
	if err != nil {
		// Once the server has named a job the undo was accepted, so only the
		// job's own failure shows it was not applied; a failure observing the
		// job, or a job the server abandoned, says nothing about it.
		if (value.State == job.Failure || value.State == job.Revoked) && !value.Lost || jobID == "" && !write.MayHaveCommitted(err) {
			return write.Result{}, fmt.Errorf("undo of transaction %s was not applied: %w", id, err)
		}
		pending.Outcome = planmodel.Uncertain
		return write.Result{}, &write.OutcomeError{Result: pending, Details: details, Err: err}
	}
	if !value.Complete {
		return write.Result{Value: details, Outcome: pending}, nil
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
