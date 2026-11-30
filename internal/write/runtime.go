package write

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/write/lock"
)

// Runtime owns the local serialization policy for a complete write workflow.
// Reads and planning may use Client; mutation entry points require a Session.
// Limits bound every session it acquires; zero leaves a limit unbounded.
type Runtime struct {
	// writer is held only to hand to the sessions this runtime acquires.
	writer      gramps.Writer
	LockPath    string
	LockTimeout time.Duration
	Diagnostics io.Writer
	Owner       lock.Owner
	Limits      planmodel.PlanLimits
}

// NewRuntime returns the runtime whose sessions send changes with writer,
// which gramps.New returned with its client, under the write lock at lockPath.
func NewRuntime(writer gramps.Writer, lockPath string) Runtime {
	return Runtime{writer: writer, LockPath: lockPath}
}

// Client returns the client for reads and planning.
func (runtime Runtime) Client() *gramps.Client { return runtime.writer.Client() }

// Session holds the lock across inspection, execution and readback, and is
// the only sender of requests that may change the tree (see Send). It cannot
// be constructed by callers and becomes unusable after Close. A session
// belongs to one goroutine.
type Session struct {
	client   *gramps.Client
	writer   gramps.Writer
	release  func()
	closed   bool
	recovery bool
	lockPath string
	limits   planmodel.PlanLimits
	// declared is the total of the session's accepted declarations.
	declared int
}

func (runtime Runtime) Acquire(ctx context.Context) (*Session, error) {
	return runtime.acquire(ctx, false)
}

// Recover acquires the mutex while a durable native fence exists. Its caller
// may inspect or finish that operation; starting another mutation is forbidden.
func (runtime Runtime) Recover(ctx context.Context) (*Session, error) {
	return runtime.acquire(ctx, true)
}

func (runtime Runtime) acquire(ctx context.Context, recovery bool) (*Session, error) {
	if runtime.Client() == nil || runtime.LockPath == "" {
		return nil, errors.New("write runtime requires a client and lock path")
	}
	take := lock.Write
	if recovery {
		take = lock.Recover
	}
	release, err := take(ctx, runtime.LockPath, runtime.Owner, runtime.LockTimeout, func() {
		if runtime.Diagnostics != nil {
			// Progress diagnostics are best effort and cannot change lock acquisition.
			_, _ = fmt.Fprintln(runtime.Diagnostics, waitingWriteDescription(runtime.LockPath))
		}
	})
	if err != nil {
		return nil, err
	}
	return &Session{client: runtime.Client(), writer: runtime.writer, release: release, recovery: recovery, lockPath: runtime.LockPath, limits: runtime.Limits}, nil
}

func (s *Session) Close() {
	if s == nil {
		return
	}
	if s.closed {
		return
	}
	s.closed = true
	if s.release != nil {
		s.release()
	}
}

// Active reports whether the session may start a new mutation: it holds the
// lock, is not a recovery session and no native fence is pending.
func (s *Session) Active() error {
	if err := s.Held(); err != nil {
		return err
	}
	if s.recovery {
		return errors.New("recovery sessions cannot start new mutations")
	}
	return lock.CheckFence(s.lockPath)
}

// Held reports whether the session still holds its lock. Workflows finishing
// an operation behind their own native fence need only this.
func (s *Session) Held() error {
	if s == nil || s.release == nil || s.closed {
		return errors.New("write session is not holding its lock")
	}
	return nil
}

func (runtime Runtime) Execute(ctx context.Context, steps []Step) (Execution, error) {
	if len(steps) == 0 {
		return Execution{Outcome: Unchanged()}, nil
	}
	session, err := runtime.Acquire(ctx)
	if err != nil {
		return Execution{}, err
	}
	defer session.Close()
	return session.Execute(ctx, steps)
}

// Execute declares the steps' record changes and runs them as a verified
// plan. A failure reports the completed, uncertain and unsent steps with
// their handles.
func (s *Session) Execute(ctx context.Context, steps []Step) (Execution, error) {
	if err := s.Active(); err != nil {
		return Execution{}, err
	}
	change, err := s.DeclareSteps(ctx, steps, 0)
	if err != nil {
		return Execution{Outcome: Unchanged(), Diff: []planmodel.RecordDiff{}}, err
	}
	return s.executePlan(ctx, change, steps)
}

// ExecuteWith runs a verified plan like Execute, sending under change, a
// declaration of the workflow that covers the steps.
func (s *Session) ExecuteWith(ctx context.Context, change Change, steps []Step) (Execution, error) {
	if err := s.Active(); err != nil {
		return Execution{}, err
	}
	return s.executePlan(ctx, change, steps)
}

func waitingWriteDescription(path string) string {
	message := "Waiting for another grmps write to finish..."
	status, err := lock.Inspect(path)
	if err == nil && status.Held && status.Owner != nil {
		owner := status.Owner
		message += fmt.Sprintf(" Owner: %s, account %s, PID %d, run %s", owner.Operation, owner.Account, owner.PID, owner.RunID)
		if owner.Plan != "" {
			message += "; plan " + owner.Plan
		}
	}
	return message
}

// Client returns the Gramps client bound to the session's lock for reads; it
// cannot send a request that changes the tree.
func (s *Session) Client() *gramps.Client { return s.client }

// LockPath returns the shared write lock path the session holds.
func (s *Session) LockPath() string { return s.lockPath }
