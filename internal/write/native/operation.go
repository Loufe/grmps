package native

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/job"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/stagedfile"
	"github.com/Loufe/grmps/internal/write"
)

// nativeOperation is one reviewed native tree mutation sharing the receipt,
// fence, job observation and verification lifecycle of native imports.
type nativeOperation interface {
	// validate checks native import command input before any server access.
	validate(input ImportInput) error
	// prepare reviews a native import against the live tree without changing it.
	prepare(ctx context.Context, client *gramps.Client, opts ImportOptions, snapshot *stagedfile.Snapshot) (ImportPlan, error)
	// request describes the single native request; dryRun asks for a
	// server-side preview where the endpoint offers one.
	request(input ImportInput, snapshot *stagedfile.Snapshot, dryRun bool) (gramps.Request, error)
	// unchanged reports a reviewed plan that needs no dispatch.
	unchanged(plan ImportPlan) bool
	// original reports whether verification needs the original file.
	original() bool
	// verify checks the live tree after the native job completed.
	verify(ctx context.Context, client *gramps.Client, receipt ImportReceipt, snapshot *stagedfile.Snapshot, interval, limit time.Duration) (resource.Object, error)
	// report sets the affected records and, when the operation knows it, the diff.
	report(receipt ImportReceipt, result *write.Result, status planmodel.Status, verified bool)
}

var nativeOperations = map[string]nativeOperation{
	"restore":       restoreOperation{},
	"import":        additiveOperation{},
	"media_archive": archiveOperation{},
	"sync":          syncOperation{},
}

func nativeOperationFor(name string) (nativeOperation, error) {
	if operation, found := nativeOperations[name]; found {
		return operation, nil
	}
	return nil, fault.InvalidInput(errors.New("invalid native import operation"))
}

func withSnapshotBody(request gramps.Request, snapshot *stagedfile.Snapshot) gramps.Request {
	request.OpenBody, request.ContentLength = snapshot.OpenBody, snapshot.Original().Bytes
	return request
}

// fileOperation holds the defaults shared by server importer uploads.
type fileOperation struct{}

func (fileOperation) original() bool                                              { return false }
func (fileOperation) report(ImportReceipt, *write.Result, planmodel.Status, bool) {}

func importerRequest(input ImportInput, snapshot *stagedfile.Snapshot, dryRun bool, suffix string) gramps.Request {
	query := url.Values{"dry_run": {fmt.Sprint(dryRun)}}
	return withSnapshotBody(gramps.Request{Method: "POST", Path: "importers/" + url.PathEscape(input.Extension) + "/file" + suffix, Query: query, ContentType: "application/octet-stream"}, snapshot)
}

func plainImporterExtension(input ImportInput) error {
	if input.Extension == "" || strings.ContainsAny(input.Extension, "/\\.") {
		return fault.InvalidInput(errors.New("--extension must be a plain importer extension (use import formats)"))
	}
	return nil
}

type restoreOperation struct{ fileOperation }

func (restoreOperation) validate(input ImportInput) error {
	if input.Extension != "gramps" {
		return fault.InvalidInput(errors.New("verified native restore requires Gramps XML (gramps)"))
	}
	return nil
}

func (restoreOperation) prepare(ctx context.Context, client *gramps.Client, opts ImportOptions, snapshot *stagedfile.Snapshot) (ImportPlan, error) {
	return prepareNativeRestore(ctx, client, opts.Input, snapshot, opts.Job.PollInterval, opts.Job.MaxWait)
}

func (restoreOperation) request(input ImportInput, snapshot *stagedfile.Snapshot, dryRun bool) (gramps.Request, error) {
	return importerRequest(input, snapshot, dryRun, "/restore"), nil
}

func (restoreOperation) unchanged(plan ImportPlan) bool {
	return restoreSummaryUnchanged(plan.Summary)
}

func (restoreOperation) original() bool { return true }

func (restoreOperation) verify(ctx context.Context, client *gramps.Client, receipt ImportReceipt, snapshot *stagedfile.Snapshot, interval, limit time.Duration) (resource.Object, error) {
	if snapshot == nil || snapshot.Original().FileDigest != receipt.Plan.Original {
		return nil, errors.New("restore verification requires the unchanged original backup")
	}
	if receipt.NativeResult != nil {
		actual, err := nativeRestoreSummary(job.NativeResponse{Complete: true, Result: receipt.NativeResult})
		if err != nil {
			return nil, err
		}
		for _, action := range []string{"to_add", "to_update", "to_delete", "unchanged"} {
			for _, kind := range resource.Types {
				if actual.Obj(action).Str(kind.Name) != receipt.Plan.Summary.Obj(action).Str(kind.Name) {
					return nil, errors.New("native restore applied a different changeset from the review; retain the receipt and inspect live state")
				}
			}
		}
	}
	before, err := resource.FingerprintTree(ctx, client)
	if err != nil {
		return nil, err
	}
	response, err := nativeImportPreview(ctx, client, receipt.Plan.Input, snapshot)
	if err != nil {
		return nil, err
	}
	response, err = waitNativeImport(ctx, job.Runtime{Client: client, PollInterval: interval}, response, limit)
	if err != nil {
		return nil, err
	}
	summary, err := nativeRestoreSummary(response)
	if err != nil {
		return nil, err
	}
	if !restoreSummaryUnchanged(summary) {
		return nil, errors.New("native records still differ from the backup; inspect a fresh restore --dry-run before another mutation")
	}
	after, err := resource.FingerprintTree(ctx, client)
	if err != nil {
		return nil, err
	}
	if before.SHA256 != after.SHA256 || before.Transaction != after.Transaction {
		return nil, fault.Conflict(errors.New("native tree changed during restore verification"))
	}
	return resource.Object{"native_record_diff": summary, "snapshot": after, "records_match_backup": true, "tree_settings_verified": false, "media_files_verified": false}, nil
}

type additiveOperation struct{ fileOperation }

func (additiveOperation) validate(input ImportInput) error {
	return plainImporterExtension(input)
}

func (additiveOperation) prepare(ctx context.Context, client *gramps.Client, opts ImportOptions, snapshot *stagedfile.Snapshot) (ImportPlan, error) {
	return prepareNativeAdditive(ctx, client, opts.Input, snapshot, opts.Job.PollInterval, opts.Job.MaxWait)
}

func (additiveOperation) request(input ImportInput, snapshot *stagedfile.Snapshot, dryRun bool) (gramps.Request, error) {
	return importerRequest(input, snapshot, dryRun, ""), nil
}

func (additiveOperation) unchanged(plan ImportPlan) bool {
	return additiveCountsEmpty(plan.Summary)
}

func (additiveOperation) verify(ctx context.Context, client *gramps.Client, receipt ImportReceipt, _ *stagedfile.Snapshot, _, _ time.Duration) (resource.Object, error) {
	return verifyNativeAdditive(ctx, client, receipt)
}

type archiveOperation struct{ fileOperation }

func (archiveOperation) validate(ImportInput) error { return nil }

func (archiveOperation) prepare(ctx context.Context, client *gramps.Client, opts ImportOptions, snapshot *stagedfile.Snapshot) (ImportPlan, error) {
	return prepareNativeArchive(ctx, client, opts.Input, snapshot)
}

func (archiveOperation) request(_ ImportInput, snapshot *stagedfile.Snapshot, dryRun bool) (gramps.Request, error) {
	if dryRun {
		return gramps.Request{}, errors.New("native media archive endpoint has no dry-run protocol")
	}
	return withSnapshotBody(gramps.Request{Method: "POST", Path: "media/archive/upload/zip", Query: url.Values{}, ContentType: "application/octet-stream"}, snapshot), nil
}

func (archiveOperation) unchanged(plan ImportPlan) bool { return len(plan.Media) == 0 }

func (archiveOperation) verify(ctx context.Context, client *gramps.Client, receipt ImportReceipt, _ *stagedfile.Snapshot, _, _ time.Duration) (resource.Object, error) {
	verification, err := verifyNativeArchive(ctx, client, receipt.Plan, receipt.NativeResult)
	if err != nil {
		return nil, err
	}
	return resource.ObjectOf(verification)
}

// report lists every planned target, those the verification found skipped
// as unchanged.
func (archiveOperation) report(receipt ImportReceipt, result *write.Result, status planmodel.Status, verified bool) {
	result.Outcome.Affected = []planmodel.Record{}
	skipped, _ := receipt.Verification["skipped_records"].([]any)
	for _, target := range receipt.Plan.Media {
		handle, recordStatus := target.Before.Str("handle"), status
		if verified && slices.Contains(skipped, any(handle)) {
			recordStatus = planmodel.Unchanged
		}
		result.Outcome.Affected = append(result.Outcome.Affected, planmodel.Record{Type: "media", Handle: handle, GrampsID: target.Before.Str("gramps_id"), Outcome: recordStatus, Verified: verified})
	}
}

// syncOperation replays desktop transactions; its review lists every changed
// record.
type syncOperation struct{}

func (syncOperation) original() bool                 { return false }
func (syncOperation) unchanged(plan ImportPlan) bool { return plan.Summary["no_op"] == true }

func (syncOperation) report(receipt ImportReceipt, result *write.Result, status planmodel.Status, verified bool) {
	changes := resource.List(receipt.Plan.Summary["changes"])
	result.Outcome.Affected = []planmodel.Record{}
	for _, change := range changes {
		recordStatus := status
		if verified {
			recordStatus = planmodel.Status(change.Str("action"))
		}
		result.Outcome.Affected = append(result.Outcome.Affected, planmodel.Record{Type: change.Str("type"), Handle: change.Str("handle"), GrampsID: change.Str("gramps_id"), Outcome: recordStatus, Verified: verified})
	}
	// The saved plan holds the summary's diff as decoded JSON.
	var diff []planmodel.RecordDiff
	data, err := resource.Encode(changes)
	if verified && err == nil && jsoninput.Decode(data, &diff) == nil {
		complete := true
		result.Diff, result.Outcome.DiffComplete = diff, &complete
	}
}

func (syncOperation) validate(input ImportInput) error {
	return endpoint.ValidateTransactionID(input.FromTransaction)
}

func (syncOperation) prepare(ctx context.Context, client *gramps.Client, opts ImportOptions, snapshot *stagedfile.Snapshot) (ImportPlan, error) {
	return prepareNativeSync(ctx, client, opts.Input, snapshot)
}

func (syncOperation) request(input ImportInput, snapshot *stagedfile.Snapshot, dryRun bool) (gramps.Request, error) {
	if dryRun {
		return gramps.Request{}, errors.New("synchronization is reviewed locally")
	}
	query := url.Values{"force": {"false"}, "background": {"true"}, "message": {input.Message}}
	return withSnapshotBody(gramps.Request{Method: "POST", Path: "transactions/", Query: query, ContentType: "application/json"}, snapshot), nil
}

func (syncOperation) verify(ctx context.Context, client *gramps.Client, receipt ImportReceipt, _ *stagedfile.Snapshot, _, _ time.Duration) (resource.Object, error) {
	return verifyNativeSync(ctx, client, receipt.Plan)
}
