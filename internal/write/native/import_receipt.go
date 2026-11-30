package native

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/Loufe/grmps/internal/atomicfile"
	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/job"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/stagedfile"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/lock"
)

// importReceiptVersion is the persisted receipt format. Receipts in any other
// format are rejected.
const importReceiptVersion = 2

// ReceiptState is a native operation receipt's saved dispatch, job and
// verification state.
type ReceiptState string

const (
	// ReceiptNotDispatched is published before the request; it was never sent.
	ReceiptNotDispatched ReceiptState = "not_dispatched"
	// ReceiptDispatching is saved immediately before the single request.
	ReceiptDispatching ReceiptState = "dispatching"
	// ReceiptRejected records a request that cannot have committed.
	ReceiptRejected ReceiptState = "rejected"
	// ReceiptUncertain records a request that may have committed.
	ReceiptUncertain ReceiptState = "uncertain"
	// ReceiptRunning records an accepted job that has not finished.
	ReceiptRunning ReceiptState = "running"
	// ReceiptFailed and ReceiptRevoked record a job the server ended without
	// success; the data may still have changed.
	ReceiptFailed  ReceiptState = "failed"
	ReceiptRevoked ReceiptState = "revoked"
	// ReceiptCompletedWithoutResult records a successful job with no result.
	ReceiptCompletedWithoutResult ReceiptState = "completed_without_result"
	// ReceiptCompletedUnverified records completion whose data is not verified.
	ReceiptCompletedUnverified ReceiptState = "completed_unverified"
	// ReceiptVerified records data checked against the reviewed plan.
	ReceiptVerified ReceiptState = "verified"
)

// Completed reports a job the receipt records as finished with its result,
// whether or not the data has been verified since.
func (s ReceiptState) Completed() bool {
	return s == ReceiptCompletedUnverified || s == ReceiptVerified
}

// NeverCommitted reports a request that was never sent or that the server
// rejected, so the operation cannot have changed the tree.
func (s ReceiptState) NeverCommitted() bool {
	return s == ReceiptNotDispatched || s == ReceiptRejected
}

// ImportReceipt is the durable record of a native server-side operation: its
// reviewed plan, the server job it dispatched, and what was observed and
// verified. It is an inspection artifact, never an instruction to repeat the
// operation.
type ImportReceipt struct {
	Version    int          `json:"version"`
	Kind       string       `json:"kind"`
	Server     string       `json:"server,omitempty"`
	Tree       string       `json:"tree,omitempty"`
	ReviewHash string       `json:"review_hash"`
	Plan       ImportPlan   `json:"intent"`
	State      ReceiptState `json:"state"`
	NativeJob  `json:"native,omitzero"`
	Updated    time.Time `json:"updated"`
	path       string
}

// NativeJob is the server job a native operation dispatched and what was
// observed and verified about it.
type NativeJob struct {
	Operation        string          `json:"operation"`
	JobID            string          `json:"job_id,omitempty"`
	JobStatus        resource.Object `json:"job_status,omitempty"`
	JobObserved      time.Time       `json:"job_observed,omitzero"`
	ObservationError string          `json:"observation_error,omitempty"`
	NativeResult     any             `json:"native_result,omitempty"`
	Verification     resource.Object `json:"verification,omitempty"`
	Started          time.Time       `json:"started,omitzero"`
}

// NewImportReceipt returns the receipt of a reviewed native operation, to be
// published at path with Create.
func NewImportReceipt(path string, plan ImportPlan, state ReceiptState) (ImportReceipt, error) {
	hash, err := plan.ReviewHash()
	if err != nil {
		return ImportReceipt{}, err
	}
	now := time.Now().UTC()
	return ImportReceipt{Version: importReceiptVersion, Kind: "native_import", Server: plan.Identity.Server, Tree: plan.Input.TargetTree, ReviewHash: hash, Plan: plan, State: state,
		NativeJob: NativeJob{Operation: plan.Input.Operation, Started: now}, Updated: now, path: path}, nil
}

// Path returns the receipt's file.
func (receipt ImportReceipt) Path() string { return receipt.path }

// Create publishes a new receipt, refusing to replace an existing file.
func (receipt ImportReceipt) Create() error {
	if err := atomicfile.MkdirAll(filepath.Dir(receipt.path), 0700); err != nil {
		return err
	}
	if err := atomicfile.Create(receipt.path, receipt.encode(fileinput.MaxBufferedInputBytes)); err != nil {
		return fmt.Errorf("create new native import receipt before any write: %w", err)
	}
	return nil
}

// Save atomically replaces the published receipt.
func (receipt *ImportReceipt) Save() error {
	receipt.Updated = time.Now().UTC()
	return atomicfile.Replace(receipt.path, receipt.encode(fileinput.MaxBufferedInputBytes))
}

// encode keeps every published checkpoint within the recovery reader's limit.
// An oversized initial plan fails before dispatch. If a later observation
// grows too large, atomic replacement preserves the last readable checkpoint.
func (receipt *ImportReceipt) encode(limit int) func(io.Writer) error {
	return func(w io.Writer) error {
		body, err := resource.Encode(receipt)
		if err != nil {
			return err
		}
		if len(body) > limit {
			return fmt.Errorf("native import receipt requires %d bytes (limit %d): %w", len(body), limit, fileinput.ErrTooLarge)
		}
		return atomicfile.Bytes(body)(w)
	}
}

// ImportReceiptView describes the saved receipt without its reviewed plan.
// Fields follow the original map's sorted key order.
type ImportReceiptView struct {
	Kind        string         `json:"kind"`
	LiveChecked bool           `json:"live_checked"`
	Native      receiptJobView `json:"native,omitzero"`
	Receipt     string         `json:"receipt"`
	ReviewHash  string         `json:"review_hash"`
	Server      string         `json:"server,omitempty"`
	State       ReceiptState   `json:"state"`
	Tree        string         `json:"tree,omitempty"`
	Updated     time.Time      `json:"updated"`
	Version     int            `json:"version"`
}

// receiptJobView is the saved job as the inspection response has always sorted it.
type receiptJobView struct {
	JobID            string          `json:"job_id,omitempty"`
	JobObserved      time.Time       `json:"job_observed,omitzero"`
	JobStatus        resource.Object `json:"job_status,omitempty"`
	NativeResult     any             `json:"native_result,omitempty"`
	ObservationError string          `json:"observation_error,omitempty"`
	Operation        string          `json:"operation"`
	Started          time.Time       `json:"started,omitzero"`
	Verification     resource.Object `json:"verification,omitempty"`
}

func (view ImportReceiptView) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line(nativeOperationLabel(view.Native.Operation), view.Tree)
	p.Fields(output.Field("Receipt", view.Receipt), output.Field("Review hash", view.ReviewHash),
		output.Field("State", view.State), output.Field("Updated", view.Updated.UTC().Format(time.DateTime)+" UTC"),
		output.Field("Observation error", view.Native.ObservationError))
	renderImportJob(p, view.Native.JobID, view.Native.JobStatus, completedImportJob(view.State, view.Native.JobStatus))
	renderReceiptNext(p, view.Receipt, view.Native.JobID, view.State)
	renderImportVerification(p, view.Native.Verification)
	return p.Err()
}

func (receipt ImportReceipt) Summary() ImportReceiptView {
	return ImportReceiptView{
		Kind: receipt.Kind, Receipt: receipt.path, ReviewHash: receipt.ReviewHash,
		Server: receipt.Server, State: receipt.State, Tree: receipt.Tree, Updated: receipt.Updated, Version: receipt.Version,
		Native: receiptJobView{JobID: receipt.JobID, JobObserved: receipt.JobObserved,
			JobStatus: receipt.JobStatus, NativeResult: receipt.NativeResult, ObservationError: receipt.ObservationError,
			Operation: receipt.Operation, Started: receipt.Started, Verification: receipt.Verification},
	}
}

// jobComplete reports native completion, including failed or revoked jobs.
// Only ReceiptVerified confirms that the reviewed data was checked.
func (receipt ImportReceipt) jobComplete() bool {
	return completedImportJob(receipt.State, receipt.JobStatus)
}

func completedImportJob(state ReceiptState, status resource.Object) bool {
	return job.State(status.Str("state")).Terminal() || state.Completed()
}

// ReadImportReceipt reads a native operation receipt offline and checks its
// input and plan against the reviewed hash.
func ReadImportReceipt(ctx context.Context, path string) (ImportReceipt, error) {
	data, err := fileinput.Read(ctx, path, fileinput.MaxBufferedInputBytes)
	if err != nil {
		return ImportReceipt{}, err
	}
	receipt := ImportReceipt{path: path}
	if err := jsoninput.DecodeStrict(data, &receipt); err != nil || receipt.Version != importReceiptVersion || receipt.Kind != "native_import" || receipt.ReviewHash == "" {
		return ImportReceipt{}, fmt.Errorf("invalid native import receipt at %s", path)
	}
	if err := receipt.Plan.Input.Validate(); err != nil {
		return ImportReceipt{}, fmt.Errorf("invalid native import receipt at %s: %w", path, err)
	}
	hash, err := receipt.Plan.ReviewHash()
	if err != nil || hash != receipt.ReviewHash {
		return ImportReceipt{}, errors.New("native import receipt plan/hash differ")
	}
	return receipt, nil
}

// startNativeImport requires the caller's shared write lock and fresh review.
// The durable receipt and fence precede dispatch, so a lost response or process
// exit cannot turn an uncertain operation into an automatic repeated mutation.
func startNativeImport(ctx context.Context, session *write.Session, plan ImportPlan, snapshot *stagedfile.Snapshot, receiptPath string) (ImportReceipt, error) {
	if snapshot.Original().FileDigest != plan.Original {
		return ImportReceipt{}, errors.New("native upload snapshot differs from reviewed file")
	}
	receiptPath, err := filepath.Abs(receiptPath)
	if err != nil {
		return ImportReceipt{}, err
	}
	receipt, err := NewImportReceipt(receiptPath, plan, ReceiptNotDispatched)
	if err != nil {
		return receipt, err
	}
	if err := receipt.Create(); err != nil {
		return receipt, err
	}
	fence := newFence(plan.Identity, plan.Input.TargetTree, plan.Input.Operation, receipt.ReviewHash)
	fence.Receipt, fence.Started = receiptPath, receipt.Started
	var response job.NativeResponse
	requested := false
	held, err := dispatchFenced(session, fence, write.NativeImport, func(change write.Change) (err error) {
		receipt.State = ReceiptDispatching
		if err := receipt.Save(); err != nil {
			return write.Rejected(err)
		}
		requested = true
		response, err = nativeImportRequest(ctx, session.Sender(change), plan.Input, snapshot, false)
		return err
	})
	if err != nil {
		if !requested {
			// The receipt just published already records not_dispatched.
			receipt.State = ReceiptNotDispatched
			return receipt, err
		}
		receipt.State = ReceiptRejected
		if held {
			receipt.State = ReceiptUncertain
		}
		return receipt, errors.Join(err, receipt.Save())
	}
	receipt.JobID, receipt.NativeResult = response.JobID, response.Result
	receipt.State, fence.State = ReceiptRunning, FenceRunning
	if response.Complete {
		receipt.State, fence.State = ReceiptCompletedUnverified, FenceCompletedUnverified
	}
	fence.JobID = response.JobID
	if err := SaveFence(session.LockPath(), fence); err != nil {
		return receipt, errors.Join(err, receipt.Save())
	}
	return receipt, receipt.Save()
}

func observeNativeImport(ctx context.Context, client *gramps.Client, receipt ImportReceipt, interval, limit time.Duration) (ImportReceipt, error) {
	if receipt.State.Completed() {
		return receipt, nil
	}
	if receipt.JobID == "" {
		return receipt, errors.New("native import has no known job ID; inspect jobs and server state before explicit recovery")
	}
	runtime := job.Runtime{Client: client, PollInterval: interval, OnStatus: func(status job.Status) error {
		receipt.JobStatus, receipt.JobObserved = resource.Object(status.Record), time.Now().UTC()
		receipt.ObservationError, receipt.NativeResult = "", nil
		switch status.State() {
		case job.Failure:
			receipt.State = ReceiptFailed
		case job.Revoked:
			receipt.State = ReceiptRevoked
		case job.Success:
			receipt.State = ReceiptCompletedWithoutResult
			if result := status.Record["result_object"]; result != nil {
				receipt.State, receipt.NativeResult = ReceiptCompletedUnverified, result
			}
		default:
			receipt.State = ReceiptRunning
		}
		return receipt.Save()
	}}
	_, err := waitNativeImport(ctx, runtime, job.NativeResponse{JobID: receipt.JobID}, limit)
	if err != nil {
		receipt.ObservationError = err.Error()
		return receipt, errors.Join(err, receipt.Save())
	}
	return receipt, nil
}

// verifyNativeImport checks the actual data and releases only this receipt's
// matching fence. It never replays the native import request.
func verifyNativeImport(ctx context.Context, client *gramps.Client, receipt ImportReceipt, snapshot *stagedfile.Snapshot, lockPath string, interval, limit time.Duration) (ImportReceipt, error) {
	if !receipt.State.Completed() {
		return receipt, errors.New("native import completion has not been confirmed; observe its job before verification")
	}
	// A previous check does not establish that the data still matches now.
	// Persist this before fresh reads so interruption cannot leave stale success.
	receipt.State, receipt.Verification = ReceiptCompletedUnverified, nil
	if err := receipt.Save(); err != nil {
		return receipt, err
	}
	identity, err := nativeImportIdentity(ctx, client, receipt.Plan.Input)
	if err != nil {
		return receipt, err
	}
	if identity.Server != receipt.Plan.Identity.Server || identity.UserName() != receipt.Plan.Identity.UserName() {
		return receipt, errors.New("native import receipt belongs to another server or account")
	}
	operation, err := nativeOperationFor(receipt.Plan.Input.Operation)
	if err != nil {
		return receipt, err
	}
	receipt.Verification, err = operation.verify(ctx, client, receipt, snapshot, interval, limit)
	if err != nil {
		return receipt, err
	}
	// A verified native receipt is kept: the caller named it with --receipt,
	// and receipt verify needs it to recheck the data and to release this
	// fence if the removal below fails.
	receipt.State = ReceiptVerified
	if err := receipt.Save(); err != nil {
		return receipt, err
	}
	fence, err := ReadFence(ctx, lockPath)
	if os.IsNotExist(err) {
		return receipt, nil
	}
	if err != nil {
		return receipt, err
	}
	if fence.ReviewHash != receipt.ReviewHash || fence.Server != identity.Server || fence.Tree != receipt.Plan.Input.TargetTree || fence.Operation != receipt.Plan.Input.Operation || fence.Receipt != receipt.Path() {
		return receipt, fault.PendingMutation(errors.New("another native mutation owns the write fence; its fence was retained"))
	}
	return receipt, atomicfile.Remove(lock.FencePath(lockPath))
}
