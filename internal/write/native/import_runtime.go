package native

import (
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/job"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/stagedfile"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/lock"
)

// runNativePhase gives each phase its own budget while retaining the command deadline.
func runNativePhase[T any](ctx context.Context, limit time.Duration, run func(context.Context) (T, error)) (T, error) {
	phase, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	return run(phase)
}

type ImportOptions struct {
	Input                    ImportInput
	DryRun                   bool
	Expect, Receipt, Staging string
	Job                      job.NativeOptions
}

func (opts *ImportOptions) Validate() error {
	if err := opts.Input.Validate(); err != nil {
		return err
	}
	return opts.validateExecution()
}

// Validate checks native operation input before any server access, including
// input re-read from a receipt.
func (input ImportInput) Validate() error {
	if input.TargetTree == "" || input.TargetTree == "-" {
		return fault.InvalidInput(errors.New("native import requires an explicit --target-tree UUID; aliases are refused"))
	}
	if err := endpoint.ArtifactID(input.TargetTree); err != nil {
		return err
	}
	operation, err := nativeOperationFor(input.Operation)
	if err != nil {
		return err
	}
	return operation.validate(input)
}

// ImportSummary is a native operation's receipt as a write reports it: the receipt file, the operation and tree, the receipt's state, whether the data was verified and what was observed of the server job. A failed write adds the fence that blocks later writes.
type ImportSummary struct {
	Receipt          string          `json:"receipt"`
	Operation        string          `json:"operation"`
	TargetTree       string          `json:"target_tree"`
	State            ReceiptState    `json:"state"`
	DataVerified     bool            `json:"data_verified"`
	JobID            string          `json:"job_id"`
	JobComplete      bool            `json:"job_complete"`
	JobStatus        resource.Object `json:"job_status"`
	JobObserved      time.Time       `json:"job_observed"`
	ObservationError string          `json:"observation_error"`
	NativeResult     any             `json:"native_result"`
	Verification     resource.Object `json:"verification"`
	Fence            string          `json:"fence,omitempty"`
}

func (r ImportSummary) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line(nativeOperationLabel(r.Operation), r.TargetTree)
	p.Fields(output.Field("Receipt", r.Receipt), output.Field("State", r.State),
		output.Field("Data verified", r.DataVerified), output.Field("Observation error", r.ObservationError))
	renderImportJob(p, r.JobID, r.JobStatus, r.JobComplete)
	renderReceiptNext(p, r.Receipt, r.JobID, r.State)
	renderImportVerification(p, r.Verification)
	return p.Err()
}

func renderImportJob(p *output.Layout, id string, status resource.Object, complete bool) {
	if id != "" {
		p.Document(job.Report{JobID: id, State: job.State(status.Str("state")), Complete: complete})
	}
}

func renderReceiptNext(p *output.Layout, file, jobID string, state ReceiptState) {
	if file == "" || jobID == "" {
		return
	}
	switch state {
	case ReceiptRunning, ReceiptCompletedUnverified, ReceiptCompletedWithoutResult:
		p.Fields(output.Field("Verify receipt", output.Command("receipt verify", nil, file)))
	}
}

func renderImportVerification(p *output.Layout, verification resource.Object) {
	p.Fields(output.Field("Records match backup", verification["records_match_backup"]),
		output.Field("Existing records unchanged", verification["existing_unchanged"]),
		output.Field("Counts match review", verification["counts_match"]),
		output.Field("Records match transactions", verification["records_match_transactions"]),
		output.Field("Records verified", verification["verified_records"]),
		output.Field("Media files verified", verification["media_files_verified"]),
		output.Field("Media metadata verified", verification["metadata_verified"]),
		output.Field("Originals still missing", verification["remaining_missing_count"]))
	if added := verification.Obj("added"); len(added) > 0 {
		renderImportCounts(p, "Records added", added)
	}
}

func nativeOperationLabel(operation string) string {
	return strings.ReplaceAll(operation, "_", " ")
}

func importSummary(receipt ImportReceipt, path string) ImportSummary {
	return ImportSummary{Receipt: path, Operation: receipt.Plan.Input.Operation, TargetTree: receipt.Plan.Input.TargetTree, State: receipt.State, DataVerified: receipt.State == ReceiptVerified,
		JobID: receipt.JobID, JobComplete: receipt.jobComplete(), JobStatus: receipt.JobStatus, JobObserved: receipt.JobObserved, ObservationError: receipt.ObservationError, NativeResult: receipt.NativeResult, Verification: receipt.Verification}
}

func nativeImportValue(receipt ImportReceipt, path string) write.Result {
	return importResult(receipt, importSummary(receipt, path))
}

// importResult reports summary, which is also what --result record prints.
// Its diff is complete only when the operation's report says so.
func importResult(receipt ImportReceipt, summary ImportSummary) write.Result {
	verified := receipt.State == ReceiptVerified
	status := planmodel.Started
	if verified {
		status = planmodel.Updated
	}
	result := write.Result{Value: summary, Record: documentRecord(summary), Outcome: planmodel.Single(planmodel.Record{Type: "tree", Handle: receipt.Plan.Input.TargetTree, Outcome: status, Verified: verified})}
	complete := false
	result.Outcome.DiffComplete = &complete
	if operation, err := nativeOperationFor(receipt.Plan.Input.Operation); err == nil {
		operation.report(receipt, &result, status, verified)
	}
	return result
}

// documentRecord is a document as the Object --result record prints. A
// document of decoded JSON always encodes; were it not to, --result record
// would print the document with its outcome instead.
func documentRecord(document any) resource.Object {
	record, err := resource.ObjectOf(document)
	if err != nil {
		return nil
	}
	return record
}

func nativeImportFailure(receipt ImportReceipt, path, lockPath string, err error) (write.Result, error) {
	if receipt.State == "" {
		// No receipt was created, so nothing was sent and nothing needs recovery.
		rejected := write.Rejected(err)
		return write.Result{Outcome: rejected.Result}, rejected
	}
	summary := importSummary(receipt, path)
	summary.DataVerified, summary.Fence = false, lock.FencePath(lockPath)
	result := importResult(receipt, summary)
	complete := false
	result.Outcome.Outcome, result.Outcome.Verified, result.Outcome.DiffComplete = planmodel.Uncertain, false, &complete
	result.Diff = nil
	for i := range result.Outcome.Affected {
		result.Outcome.Affected[i].Outcome = planmodel.Uncertain
		result.Outcome.Affected[i].Verified = false
	}
	if receipt.State.NeverCommitted() {
		result.Outcome.Outcome, result.Outcome.Affected = planmodel.Unchanged, []planmodel.Record{}
	}
	result.Outcome.Recovery = []string{"Inspect the receipt with receipt show and the native job. Use receipt verify with the receipt to verify data; never repeat the mutation while its fence remains.", "Inspect tree pending status/release if dispatch has no job ID or the native job failed."}
	return result, &write.OutcomeError{Result: result.Outcome, Details: summary, Err: err}
}

func Import(ctx context.Context, runtime write.Runtime, opts ImportOptions) (write.Result, error) {
	if err := opts.Validate(); err != nil {
		return write.Result{}, err
	}
	var err error
	opts.Input.File, err = filepath.Abs(opts.Input.File)
	if err != nil {
		return write.Result{}, err
	}
	snapshot, err := runNativePhase(ctx, opts.Job.MaxWait, func(ctx context.Context) (*stagedfile.Snapshot, error) {
		return stagedfile.SnapshotFile(ctx, opts.Input.File, fileinput.FileDigest{}, opts.Staging)
	})
	if err != nil {
		return write.Result{}, err
	}
	defer func() { _ = snapshot.Close() }()
	return applyNativeImport(ctx, runtime, opts, snapshot)
}

func applyNativeImport(ctx context.Context, runtime write.Runtime, opts ImportOptions, snapshot *stagedfile.Snapshot) (write.Result, error) {
	operation, err := nativeOperationFor(opts.Input.Operation)
	if err != nil {
		return write.Result{}, err
	}
	return write.ReviewFlow[ImportPlan, write.Result]{
		Prepare: func(ctx context.Context, client *gramps.Client) (ImportPlan, string, error) {
			plan, err := runNativePhase(ctx, opts.Job.MaxWait, func(ctx context.Context) (ImportPlan, error) {
				return operation.prepare(ctx, client, opts, snapshot)
			})
			if err != nil {
				return plan, "", err
			}
			hash, err := plan.ReviewHash()
			return plan, hash, err
		},
		Stale: "native tree or reviewed input changed since review; no mutation sent",
		Preview: func(plan ImportPlan, hash string) (write.Result, error) {
			return write.Result{Value: ImportPreview{PreviewHead: write.PreviewHead{DryRun: true, ReviewHash: hash}, ImportChanges: plan.changes(), Original: plan.Original, Baseline: plan.Baseline}}, nil
		},
		Send: func(ctx context.Context, session *write.Session, plan ImportPlan) (write.Result, error) {
			return sendNativeImport(ctx, runtime, session, operation, opts, snapshot, plan)
		},
	}.Run(ctx, runtime, opts.review())
}

// ImportChanges names a native operation, its target tree and the changes its review found.
type ImportChanges struct {
	Operation  string          `json:"operation"`
	TargetTree string          `json:"target_tree"`
	Changes    resource.Object `json:"changes"`
}

func (plan ImportPlan) changes() ImportChanges {
	return ImportChanges{Operation: plan.Input.Operation, TargetTree: plan.Input.TargetTree, Changes: plan.Summary}
}

// ImportPreview is a native operation's dry run: its changes and the file and tree state the review binds.
type ImportPreview struct {
	write.PreviewHead
	ImportChanges
	Original fileinput.FileDigest     `json:"original"`
	Baseline resource.TreeFingerprint `json:"baseline"`
}

func (v ImportPreview) ApplyFlags() []string { return []string{"receipt"} }

func (v ImportPreview) WriteText(w io.Writer) error {
	p := output.NewText(w)
	v.renderText(p)
	if v.Original.SHA256 != "" {
		p.Fields(output.Field("Input bytes", v.Original.Bytes), output.Field("Input SHA256", v.Original.SHA256))
	}
	v.RenderText(p)
	return p.Err()
}

func (r ImportChanges) renderText(p *output.Layout) {
	p.Line(nativeOperationLabel(r.Operation), r.TargetTree)
	counts := resource.Object{}
	for _, kind := range resource.Types {
		if count, ok := r.Changes[kind.Name]; ok {
			counts[kind.Name] = count
		}
	}
	if len(counts) > 0 {
		renderImportCounts(p, "Records to add", counts)
	}
	for _, action := range []struct{ key, label string }{
		{"to_add", "Records to add"}, {"to_update", "Records to update"},
		{"to_delete", "Records to delete"}, {"unchanged", "Unchanged records"},
	} {
		if counts := r.Changes.Obj(action.key); len(counts) > 0 {
			renderImportCounts(p, action.label, counts)
		}
	}
	p.Fields(output.Field("Transactions", r.Changes["transactions"]),
		output.Field("Changed records", r.Changes["changed_records"]), output.Field("Archive files", r.Changes["archive_files"]),
		output.Field("Originals missing before", r.Changes["missing_before"]))
	renderArchiveTargets(p, r.Changes)
}

func renderArchiveTargets(p *output.Layout, changes resource.Object) {
	restorable := resource.List(changes["targets"])
	if len(restorable) > 0 {
		resource.CompleteListing(restorable).RenderText(p, "Restorable originals", "", []string{"ID", "Archive member"}, func(record resource.Object) []string {
			return []string{record.Str("gramps_id"), record.Str("member")}
		})
	}
	unresolved := resource.List(changes["unresolved_records"])
	if len(unresolved) > 0 {
		resource.CompleteListing(unresolved).RenderText(p, "Unresolved originals", "", []string{"ID", "Path"}, func(record resource.Object) []string {
			return []string{record.Str("gramps_id"), record.Str("path")}
		})
	}
}

func renderImportCounts(p *output.Layout, title string, counts resource.Object) {
	p.Section(title, len(counts), func(p *output.Layout) {
		var fields []output.Pair
		for _, kind := range slices.Sorted(maps.Keys(counts)) {
			fields = append(fields, output.Field(kind, counts[kind]))
		}
		p.Fields(fields...)
	})
}

// ImportUnchanged reports a reviewed native operation with nothing to change, which is never dispatched.
type ImportUnchanged struct {
	ImportChanges
	NoDispatch bool `json:"no_dispatch"`
}

func (r ImportUnchanged) WriteText(w io.Writer) error {
	p := output.NewText(w)
	r.renderText(p)
	p.Line("No changes to dispatch")
	return p.Err()
}

// review binds the operation to its dry run; every execution needs the
// reviewed hash.
func (opts ImportOptions) review() write.Review {
	return write.Review{Expect: opts.Expect, DryRun: opts.DryRun, Required: true}
}

// sendNativeImport starts a native operation prepared under the session's
// lock, then observes and verifies it.
func sendNativeImport(ctx context.Context, runtime write.Runtime, session *write.Session, operation nativeOperation, opts ImportOptions, snapshot *stagedfile.Snapshot, plan ImportPlan) (write.Result, error) {
	if operation.unchanged(plan) {
		return write.NoChange(ImportUnchanged{ImportChanges: plan.changes(), NoDispatch: true}), nil
	}
	receipt, err := runNativePhase(ctx, opts.Job.MaxWait, func(ctx context.Context) (ImportReceipt, error) {
		if err := session.Active(); err != nil {
			return ImportReceipt{}, err
		}
		return startNativeImport(ctx, session, plan, snapshot, opts.Receipt)
	})
	if err != nil {
		return nativeImportFailure(receipt, opts.Receipt, runtime.LockPath, err)
	}
	if !opts.Job.Wait && receipt.State == ReceiptRunning {
		result := nativeImportValue(receipt, opts.Receipt)
		result.Outcome.Recovery = []string{"Use receipt verify with this receipt after the native job finishes; its durable fence blocks subsequent CLI writes."}
		return result, nil
	}
	receipt, err = observeNativeImport(ctx, runtime.Client(), receipt, opts.Job.PollInterval, opts.Job.MaxWait)
	if err != nil {
		return nativeImportFailure(receipt, opts.Receipt, runtime.LockPath, err)
	}
	// The job has finished; an interrupt now still completes verification.
	return finishNativeImport(context.WithoutCancel(ctx), session, receipt, snapshot, opts.Receipt, opts.Job)
}

// finishNativeImport verifies the data of a finished native job under the
// held session and reports the receipt at path.
func finishNativeImport(ctx context.Context, session *write.Session, receipt ImportReceipt, snapshot *stagedfile.Snapshot, path string, opts job.NativeOptions) (write.Result, error) {
	receipt, err := runNativePhase(ctx, opts.MaxWait, func(ctx context.Context) (ImportReceipt, error) {
		if err := session.Held(); err != nil {
			return ImportReceipt{}, err
		}
		return verifyNativeImport(ctx, session.Client(), receipt, snapshot, session.LockPath(), opts.PollInterval, opts.MaxWait)
	})
	if err != nil {
		return nativeImportFailure(receipt, path, session.LockPath(), err)
	}
	return nativeImportValue(receipt, path), nil
}

func RecoverImport(ctx context.Context, runtime write.Runtime, path, file string, noActive bool, opts job.NativeOptions) (write.Result, error) {
	if err := opts.Validate(); err != nil {
		return write.Result{}, err
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return write.Result{}, err
	}
	preflight, cancel := context.WithTimeout(ctx, opts.MaxWait)
	defer cancel()
	session, err := runtime.Recover(preflight)
	if err != nil {
		return write.Result{}, err
	}
	defer session.Close()
	receipt, err := ReadImportReceipt(ctx, path)
	if err != nil {
		return write.Result{}, err
	}
	if receipt.State.NeverCommitted() {
		return write.Result{}, errors.New("receipt records no accepted dispatch; prepare a new reviewed operation")
	}
	identity, err := nativeImportIdentity(preflight, runtime.Client(), receipt.Plan.Input)
	if err != nil {
		return write.Result{}, err
	}
	if identity.Server != receipt.Plan.Identity.Server || identity.UserName() != receipt.Plan.Identity.UserName() {
		return write.Result{}, errors.New("receipt belongs to another server or account")
	}
	fence, fenceErr := ReadFence(ctx, runtime.LockPath)
	if fenceErr != nil && !os.IsNotExist(fenceErr) {
		return write.Result{}, fenceErr
	}
	if fenceErr == nil {
		if fence.ReviewHash != receipt.ReviewHash || fence.Receipt != path {
			return write.Result{}, fault.PendingMutation(errors.New("another native mutation owns the write fence"))
		}
		if receipt.JobID == "" {
			receipt.JobID = fence.JobID
		}
	}
	if receipt.JobID == "" && !receipt.State.Completed() {
		if !noActive {
			return write.Result{}, fault.PendingMutation(errors.New("unknown dispatch outcome: inspect native jobs/server, then run " + output.Command("receipt verify", []output.Flag{{Name: "no-active-job", Value: "true"}}, path)))
		}
		receipt.State = ReceiptCompletedUnverified
	}
	cancel()
	if !receipt.State.Completed() {
		if !opts.Wait {
			return nativeImportValue(receipt, path), nil
		}
		receipt, err = observeNativeImport(ctx, runtime.Client(), receipt, opts.PollInterval, opts.MaxWait)
		if err != nil {
			return nativeImportFailure(receipt, path, runtime.LockPath, err)
		}
	}
	operation, err := nativeOperationFor(receipt.Plan.Input.Operation)
	if err != nil {
		return write.Result{}, err
	}
	var snapshot *stagedfile.Snapshot
	if operation.original() {
		if file == "" {
			file = receipt.Plan.Input.File
		}
		snapshot, err = runNativePhase(ctx, opts.MaxWait, func(ctx context.Context) (*stagedfile.Snapshot, error) {
			return stagedfile.SnapshotFile(ctx, file, receipt.Plan.Original, "")
		})
		if err != nil {
			return nativeImportFailure(receipt, path, runtime.LockPath, err)
		}
		defer func() { _ = snapshot.Close() }()
	} else if file != "" {
		return write.Result{}, errors.New("--file applies only to restore verification")
	}
	return finishNativeImport(ctx, session, receipt, snapshot, path, opts)
}

// validateExecution checks job limits and the review and, unless reviewing,
// requires a new receipt, whose path it makes absolute.
func (opts *ImportOptions) validateExecution() error {
	if err := opts.Job.Validate(); err != nil {
		return err
	}
	if err := opts.review().Validate(); err != nil {
		return err
	}
	if opts.DryRun {
		return nil
	}
	if opts.Receipt == "" {
		return fault.InvalidInput(errors.New("native import execution requires a new private --receipt file"))
	}
	receipt, err := filepath.Abs(opts.Receipt)
	if err != nil {
		return err
	}
	opts.Receipt = receipt
	if _, err := os.Lstat(receipt); err == nil {
		return fault.InvalidInput(errors.New("native import receipt already exists; recover it instead of replacing it"))
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
