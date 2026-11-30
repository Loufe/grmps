package native

import (
	"context"
	"errors"
	"io"
	"os"

	"github.com/Loufe/grmps/internal/atomicfile"
	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/job"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/lock"
)

// fenceRecovery is the recovery for a native job whose fence remains.
const fenceRecovery = "Inspect tree pending status and the affected data, and release the fence with reviewed tree pending release only once the native job has ended; never redispatch while the fence remains."

// maintenancePlan is a reviewed tree maintenance operation: the fence its
// dispatch saves and the dry-run preview.
type maintenancePlan struct {
	fence   Fence
	preview MaintenancePreview
}

// MaintenancePreview is a tree maintenance dry run: the operation and the tree it runs on.
type MaintenancePreview struct {
	write.PreviewHead
	Operation string          `json:"operation"`
	Tree      resource.Object `json:"tree"`
}

func (v MaintenancePreview) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line(nativeOperationLabel(v.Operation), v.Tree.Str("id"), v.Tree.Str("name"))
	v.RenderText(p)
	return p.Err()
}

func (plan maintenancePlan) ReviewHash() (string, error) { return plan.fence.ReviewHash, nil }
func (plan maintenancePlan) Preview(string) output.Text  { return plan.preview }

func maintenanceReview(ctx context.Context, client *gramps.Client, target, action string) (maintenancePlan, error) {
	identity, err := endpoint.AdminIdentity(ctx, client)
	if err != nil {
		return maintenancePlan{}, err
	}
	tree, err := endpoint.AdminRead(ctx, client, "tree", target)
	if err != nil {
		return maintenancePlan{}, err
	}
	review := struct {
		Identity endpoint.Identity
		Tree     resource.Object
		Action   string
	}{identity, tree, action}
	hash, err := planmodel.Hash(review)
	if err != nil {
		return maintenancePlan{}, err
	}
	return maintenancePlan{newFence(identity, tree.Str("id"), action, hash), MaintenancePreview{PreviewHead: write.PreviewHead{DryRun: true, ReviewHash: hash}, Operation: action, Tree: tree}}, nil
}

func TreeMaintenance(ctx context.Context, runtime write.Runtime, target, action string, dryRun bool, expect string, options job.NativeOptions) (write.Result, error) {
	if err := options.Validate(); err != nil {
		return write.Result{}, err
	}
	return maintenanceWrite(target, action, options).Run(ctx, runtime, write.Review{Expect: expect, DryRun: dryRun, Required: true})
}

// maintenanceWrite fences the native job before dispatch and releases the
// fence only after verified completion.
func maintenanceWrite(target, action string, options job.NativeOptions) write.Reviewed[maintenancePlan] {
	return write.Reviewed[maintenancePlan]{
		Prepare: func(ctx context.Context, client *gramps.Client) (maintenancePlan, error) {
			return maintenanceReview(ctx, client, target, action)
		},
		Stale: "tree maintenance state changed since review; no write sent",
		Dispatch: func(ctx context.Context, session *write.Session, plan maintenancePlan) (write.Result, error) {
			return dispatchTreeMaintenance(ctx, session, plan.fence, options)
		},
	}
}

// MaintenanceResult reports a tree maintenance job: the tree, the operation and the fence that blocks writes until it ends, the job's report, the last job status when waiting failed and, once completion is verified, the tree's fresh metadata.
type MaintenanceResult struct {
	Tree      string `json:"tree"`
	Operation string `json:"operation"`
	Fence     string `json:"fence"`
	*job.Report
	Job                resource.Object `json:"job,omitempty"`
	TreeMetadata       resource.Object `json:"tree_metadata,omitempty"`
	CompletionVerified bool            `json:"completion_verified,omitempty"`
}

func (r MaintenanceResult) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line(nativeOperationLabel(r.Operation), r.Tree, r.TreeMetadata.Str("name"))
	if r.Report != nil {
		p.Document(*r.Report)
	}
	p.Fields(output.Field("Completion verified", r.CompletionVerified))
	return p.Err()
}

func dispatchTreeMaintenance(ctx context.Context, session *write.Session, fence Fence, options job.NativeOptions) (write.Result, error) {
	client, lockPath, action := session.Client(), session.LockPath(), fence.Operation
	value := MaintenanceResult{Tree: fence.Tree, Operation: action, Fence: lock.FencePath(lockPath)}
	uncertain := func(err error) (write.Result, error) {
		return write.Result{}, &write.OutcomeError{Result: planmodel.Single(planmodel.Record{Type: "tree", Handle: fence.Tree, Outcome: planmodel.Uncertain}, fenceRecovery), Details: value, Err: err}
	}
	// Save the job ID before waiting; NativeOperation with wait=false dispatches once.
	startOptions := options
	startOptions.Wait = false
	// Native migration returns null synchronously. Completion is
	// confirmed by HTTP success or the existing job, then fresh tree metadata.
	var operation *job.OperationResult
	held, err := dispatchFenced(session, fence, write.TreeMaintenance, func(change write.Change) (err error) {
		operation, err = job.NativeOperation(ctx, client, session.Sender(change), endpoint.TreePath(fence.Tree)+"/"+action, nil, startOptions, action == "migrate")
		return err
	})
	value.Report = operation.Report()
	if err != nil {
		if !held {
			return write.Result{}, write.Rejected(endpoint.AdminCapabilityError(err))
		}
		return uncertain(err)
	}
	fence.JobID = operation.JobID
	fence.State = FencePending
	if err := SaveFence(lockPath, fence); err != nil {
		return uncertain(err)
	}
	if !operation.Complete && options.Wait {
		finished, err := waitMaintenanceJob(ctx, client, fence.JobID, options)
		if err != nil {
			value.Job = finished
			return uncertain(err)
		}
		operation.Complete, operation.State, operation.Result = true, job.Success, finished["result_object"]
		value.Report = operation.Report()
	}
	if !operation.Complete {
		return write.Result{Value: value, Record: documentRecord(value), Outcome: planmodel.Single(planmodel.Record{Type: "tree", Handle: fence.Tree, Outcome: planmodel.Started}, fenceRecovery)}, nil
	}
	metadata, err := runNativePhase(ctx, options.MaxWait, func(ctx context.Context) (resource.Object, error) {
		return endpoint.AdminRead(ctx, client, "tree", fence.Tree)
	})
	if err != nil {
		return uncertain(err)
	}
	if metadata.Str("id") != fence.Tree {
		return uncertain(errors.New("completed maintenance returned a different tree identity"))
	}
	if err := atomicfile.Remove(lock.FencePath(lockPath)); err != nil {
		return uncertain(err)
	}
	value.TreeMetadata, value.CompletionVerified = metadata, true
	outcome := planmodel.Single(planmodel.Record{Type: "tree", Handle: fence.Tree, Outcome: planmodel.Updated})
	complete := false
	outcome.DiffComplete = &complete
	return write.Result{Value: value, Record: documentRecord(value), Outcome: outcome}, nil
}

func waitMaintenanceJob(ctx context.Context, client *gramps.Client, id string, options job.NativeOptions) (resource.Object, error) {
	status, err := (job.Runtime{Client: client, PollInterval: options.PollInterval}).Wait(ctx, id, options.MaxWait)
	return status.Record, err
}

// PendingStatus reports whether a background tree job's fence blocks writes and, when one does, its status.
type PendingStatus struct {
	Pending bool `json:"pending"`
	*FenceStatus
}

func (r PendingStatus) WriteText(w io.Writer) error {
	p := output.NewText(w)
	if r.FenceStatus != nil {
		p.Document(*r.FenceStatus)
	} else {
		p.Line("No pending tree operation")
	}
	return p.Err()
}

func PendingMutation(ctx context.Context, runtime write.Runtime, action, expect string, noActive bool) (PendingStatus, error) {
	session, err := runtime.Recover(ctx)
	if err != nil {
		return PendingStatus{}, err
	}
	defer session.Close()
	if err := session.Held(); err != nil {
		return PendingStatus{}, err
	}
	fence, err := ReadFence(ctx, session.LockPath())
	if errors.Is(err, os.ErrNotExist) {
		return PendingStatus{}, nil
	}
	if err != nil {
		return PendingStatus{}, err
	}
	status, err := nativeFenceStatus(ctx, session.Client(), fence)
	if err != nil {
		return PendingStatus{}, err
	}
	if action == "release" {
		if expect == "" || expect != status.RecoveryHash {
			return PendingStatus{}, fault.StaleReview(errors.New("release requires the exact --expect recovery_hash from tree pending status"))
		}
		if !status.CanRelease && (!noActive || fence.JobID != "") {
			return PendingStatus{}, fault.PendingMutation(errors.New("native job is active or unverified; no fence released"))
		}
		if err := atomicfile.Remove(lock.FencePath(session.LockPath())); err != nil {
			return PendingStatus{}, err
		}
		status.Released, status.ReviewedNoActiveJob = true, &noActive
	}
	return PendingStatus{Pending: true, FenceStatus: &status}, nil
}
