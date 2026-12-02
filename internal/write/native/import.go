package native

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/job"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/stagedfile"
)

type ImportInput struct {
	Operation       string `json:"operation"`
	File            string `json:"file"`
	Extension       string `json:"extension"`
	TargetTree      string `json:"target_tree"`
	FromTransaction string `json:"from_transaction,omitempty"`
	Message         string `json:"message,omitempty"`
}

type ImportPlan struct {
	Input    ImportInput              `json:"input"`
	Identity endpoint.Identity        `json:"identity"`
	Original fileinput.FileDigest     `json:"original"`
	Baseline resource.TreeFingerprint `json:"baseline"`
	Summary  resource.Object          `json:"summary"`
	// Media-archive matching and exact native metadata snapshots are populated
	// separately; the restore route owns all ten native record namespaces.
	Media         []ArchiveTarget           `json:"media,omitempty"`
	MediaBefore   []resource.Object         `json:"media_before,omitempty"`
	MissingBefore []string                  `json:"missing_before,omitempty"`
	Transactions  []resource.Object         `json:"transactions,omitempty"`
	TreeBefore    []resource.RecordSnapshot `json:"tree_before,omitempty"`
	// Additive imports retain existing handles by type to prove they survive unchanged.
	BaselineHandles map[string][]string `json:"baseline_handles,omitempty"`
}

type ArchiveTarget struct {
	Before   resource.Object      `json:"before"`
	Member   string               `json:"member"`
	Checksum string               `json:"checksum"`
	Original fileinput.FileDigest `json:"original"`
	// Path is the record's path after the import, set when the server
	// matches the member by file name and stores the member's name.
	// PathMayStay accepts the unchanged path instead (archiveMatch).
	Path        string `json:"path,omitempty"`
	PathMayStay bool   `json:"path_may_stay,omitempty"`
}

// nativeImportIdentity checks the active account against validated input.
func nativeImportIdentity(ctx context.Context, client *gramps.Client, input ImportInput) (endpoint.Identity, error) {
	identity, err := endpoint.AdminIdentity(ctx, client)
	if err != nil {
		return endpoint.Identity{}, err
	}
	if identity.Tree != input.TargetTree {
		return endpoint.Identity{}, &gramps.SessionError{Message: "native import target differs from the token's active tree; use credentials for the intended tree"}
	}
	// The archive job includes private media (api/tasks.py:779-781), while
	// its catalog reads are filtered: see the media archive visibility gap. Other
	// operations read history, which enforces ViewPrivate on the server.
	if input.Operation == "media_archive" && !identity.Has("ViewPrivate") {
		return endpoint.Identity{}, &gramps.PermissionError{Message: "media archive review requires ViewPrivate permission for a complete media catalog"}
	}
	return identity, nil
}

// nativeImportPreview sends the dry-run form of the operation, which the
// server computes without changing the tree.
func nativeImportPreview(ctx context.Context, client *gramps.Client, input ImportInput, snapshot *stagedfile.Snapshot) (job.NativeResponse, error) {
	return nativeImportRequest(ctx, client.Do, input, snapshot, true)
}

func nativeImportRequest(ctx context.Context, send job.Send, input ImportInput, snapshot *stagedfile.Snapshot, dryRun bool) (job.NativeResponse, error) {
	operation, err := nativeOperationFor(input.Operation)
	if err != nil {
		return job.NativeResponse{}, err
	}
	request, err := operation.request(input, snapshot, dryRun)
	if err != nil {
		return job.NativeResponse{}, err
	}
	response, err := send(ctx, request)
	if err != nil {
		return job.NativeResponse{}, err
	}
	parsed, err := job.ParseNativeResponse(request, response.Body)
	if err == nil && response.StatusCode == http.StatusAccepted && parsed.Complete {
		return parsed, errors.New("native mutation was accepted without a usable task ID; inspect native jobs before explicit recovery")
	}
	if err == nil && parsed.Complete && parsed.Result == nil {
		return parsed, errors.New("native import completed without a usable result; inspect native jobs before repeating")
	}
	return parsed, err
}

// waitNativeImport awaits a queued import and requires a usable result.
func waitNativeImport(ctx context.Context, runtime job.Runtime, response job.NativeResponse, limit time.Duration) (job.NativeResponse, error) {
	response, err := runtime.Await(ctx, response, limit)
	if err == nil && response.Result == nil {
		response.Complete = false
		err = errors.New("native import job completed without a usable result; inspect its job ID")
	}
	return response, err
}

func nativeRestoreSummary(response job.NativeResponse) (resource.Object, error) {
	object, ok := response.Result.(map[string]any)
	if !response.Complete || !ok {
		return nil, errors.New("native restore preview returned no summary")
	}
	summary := resource.Object(object)
	for _, action := range []string{"to_add", "to_update", "to_delete", "unchanged"} {
		counts := summary.Obj(action)
		if counts == nil {
			return nil, errors.New("native restore summary omitted record counts")
		}
		for _, kind := range resource.Types {
			if !validNativeCount(counts.Str(kind.Name)) {
				return nil, fmt.Errorf("invalid native restore %s/%s count", action, kind.Name)
			}
		}
	}
	return summary, nil
}

// validNativeCount accepts a decimal nonnegative count that fits an int64.
func validNativeCount(value string) bool {
	if value == "" || strings.Trim(value, "0123456789") != "" {
		return false
	}
	_, err := strconv.ParseInt(value, 10, 64)
	return err == nil
}

func restoreSummaryUnchanged(summary resource.Object) bool {
	for _, action := range []string{"to_add", "to_update", "to_delete"} {
		for _, kind := range resource.Types {
			if summary.Obj(action).Str(kind.Name) != "0" {
				return false
			}
		}
	}
	return true
}

func prepareNativeRestore(ctx context.Context, client *gramps.Client, input ImportInput, snapshot *stagedfile.Snapshot, interval, limit time.Duration) (ImportPlan, error) {
	plan := ImportPlan{Input: input, Original: snapshot.Original().FileDigest}
	var err error
	plan.Identity, err = nativeImportIdentity(ctx, client, input)
	if err != nil {
		return plan, err
	}
	plan.Baseline, err = resource.FingerprintTree(ctx, client)
	if err != nil {
		return plan, err
	}
	response, err := nativeImportPreview(ctx, client, input, snapshot)
	if err != nil {
		return plan, err
	}
	response, err = waitNativeImport(ctx, job.Runtime{Client: client, PollInterval: interval}, response, limit)
	if err != nil {
		return plan, fmt.Errorf("native restore preview stopped (job %s); it changes no records: %w", response.JobID, err)
	}
	plan.Summary, err = nativeRestoreSummary(response)
	if err != nil {
		return plan, err
	}
	fresh, err := resource.FingerprintTree(ctx, client)
	if err != nil {
		return plan, err
	}
	if !reflect.DeepEqual(plan.Baseline, fresh) {
		return plan, fault.Conflict(errors.New("native tree changed while the restore changeset was computed; retry"))
	}
	return plan, nil
}

// ReviewHash is the plan's saved hash, which its import receipt stores.
func (plan ImportPlan) ReviewHash() (string, error) { return planmodel.SavedHash(plan) }
