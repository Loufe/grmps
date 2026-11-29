// Package native runs fenced server-side Gramps operations under the shared
// write lock: imports, restores and syncs, and tree maintenance. A durable
// fence and receipt precede each dispatch, so an uncertain operation is
// verified rather than repeated. Undo is a plain server job without either,
// and raw API calls are ordinary requests under the write lock.
package native

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/Loufe/grmps/internal/atomicfile"
	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/job"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/lock"
)

// fenceVersion is the persisted fence format. Fences in any other format are
// rejected.
const fenceVersion = 1

// FenceState is a native mutation fence's saved dispatch state.
type FenceState string

const (
	// FenceDispatching is published before the single request is sent.
	FenceDispatching FenceState = "dispatching"
	// FencePending records a maintenance job the server accepted.
	FencePending FenceState = "pending"
	// FenceRunning records an accepted import, restore or sync job.
	FenceRunning FenceState = "running"
	// FenceCompletedUnverified records a request the server reported complete
	// whose data has not been verified.
	FenceCompletedUnverified FenceState = "completed_unverified"
)

type Fence struct {
	Version    int        `json:"version"`
	Server     string     `json:"server"`
	Tree       string     `json:"tree"`
	Actor      string     `json:"actor"`
	Operation  string     `json:"operation"`
	ReviewHash string     `json:"review_hash"`
	JobID      string     `json:"job_id,omitempty"`
	Receipt    string     `json:"receipt,omitempty"`
	State      FenceState `json:"state"`
	Started    time.Time  `json:"started"`
}

// newFence returns a dispatching fence for one reviewed native operation by
// identity on tree, started now.
func newFence(identity endpoint.Identity, tree, operation, reviewHash string) Fence {
	return Fence{Version: fenceVersion, Server: identity.Server, Tree: tree, Actor: identity.UserName(), Operation: operation, ReviewHash: reviewHash, State: FenceDispatching, Started: time.Now().UTC()}
}

func ReadFence(ctx context.Context, lockPath string) (Fence, error) {
	path := lock.FencePath(lockPath)
	data, err := fileinput.Read(ctx, path, fileinput.MaxBufferedInputBytes)
	if err != nil {
		return Fence{}, err
	}
	var fence Fence
	if jsoninput.DecodeStrict(data, &fence) != nil || fence.Version != fenceVersion || fence.Server == "" || fence.Tree == "" || fence.Operation == "" || fence.ReviewHash == "" {
		return fence, errors.New("invalid native mutation fence; inspect the private fence file before recovery")
	}
	return fence, nil
}

func SaveFence(lockPath string, fence Fence) error {
	return atomicfile.Replace(lock.FencePath(lockPath), atomicfile.JSON(fence))
}

// dispatchFenced publishes fence as a new file, refusing to replace any
// existing fence, then calls send exactly once with the change that sends
// behind it. held reports whether the fence remains: it is false when nothing
// can have changed, because the fence was not published or send failed in a
// way that cannot have committed and the fence was released. A held fence with
// an error means the outcome is uncertain. send reports pre-request failures
// as rejected so the fence is released.
func dispatchFenced(session *write.Session, fence Fence, exemption write.Exemption, send func(write.Change) error) (held bool, err error) {
	path := lock.FencePath(session.LockPath())
	change, err := session.Fence(exemption, func() error {
		if err := atomicfile.Create(path, atomicfile.JSON(fence)); err != nil {
			return fmt.Errorf("publish native mutation fence: %w", err)
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	err = send(change)
	if err == nil {
		return true, nil
	}
	if write.MayHaveCommitted(err) {
		return true, err
	}
	if removeErr := atomicfile.Remove(path); removeErr != nil {
		return true, errors.Join(err, removeErr)
	}
	return false, err
}

// Hash identifies the fence that a reviewed release must name.
func (fence Fence) Hash() (string, error) { return planmodel.SavedHash(fence) }

// FenceStatus is a pending fence: the fence, the hash a reviewed release names, whether the server confirmed its job ended and, after a release, that the fence was released.
type FenceStatus struct {
	Fence               Fence           `json:"fence"`
	RecoveryHash        string          `json:"recovery_hash"`
	RemoteChecked       bool            `json:"remote_checked"`
	CanRelease          bool            `json:"can_release"`
	Recovery            string          `json:"recovery,omitempty"`
	Job                 resource.Object `json:"job,omitempty"`
	Released            bool            `json:"released,omitempty"`
	ReviewedNoActiveJob *bool           `json:"reviewed_no_active_job,omitempty"`
}

func (r FenceStatus) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line(nativeOperationLabel(r.Fence.Operation), r.Fence.Tree)
	p.Fields(output.Field("State", r.Fence.State), output.Field("Receipt", r.Fence.Receipt),
		output.Field("Recovery hash", r.RecoveryHash), output.Field("Can release", r.CanRelease),
		output.Field("Released", r.Released), output.Field("Recovery", r.Recovery))
	if r.Fence.JobID != "" {
		state := job.State(r.Job.Str("state"))
		p.Document(job.Report{JobID: r.Fence.JobID, State: state, Complete: state.Terminal()})
	}
	return p.Err()
}

// nativeFenceStatus checks the configured server and active token tree. A heartbeat or local PID
// cannot prove a remote task has finished.
func nativeFenceStatus(ctx context.Context, client *gramps.Client, fence Fence) (FenceStatus, error) {
	server := client.BaseURL()
	if server != fence.Server {
		return FenceStatus{}, errors.New("pending mutation belongs to another server; use its own saved account")
	}
	identity, err := endpoint.AdminIdentity(ctx, client)
	if err != nil {
		return FenceStatus{}, err
	}
	if identity.Tree != fence.Tree {
		return FenceStatus{}, errors.New("pending mutation belongs to another tree; use an account for its saved tree")
	}

	hash, err := fence.Hash()
	if err != nil {
		return FenceStatus{}, err
	}
	status := FenceStatus{Fence: fence, RecoveryHash: hash}
	if fence.JobID == "" {
		status.Recovery = "Dispatch outcome has no job ID. Inspect native jobs and server state before reviewed release with --no-active-job."
		return status, nil
	}
	current, err := (job.Runtime{Client: client}).Get(ctx, fence.JobID)
	if err != nil {
		return status, err
	}
	status.Job, status.RemoteChecked, status.CanRelease = current.Record, true, current.State().Terminal()
	return status, nil
}
