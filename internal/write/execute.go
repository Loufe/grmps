package write

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/observe"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
)

// executePlan runs the steps in order under change and returns each record as
// stored. It stops at the first failure, naming the steps that completed and
// those not started.
func (s *Session) executePlan(ctx context.Context, change Change, steps []Step) (Execution, error) {
	if err := CheckPersonWriteSteps(ctx, s.client, steps); err != nil {
		return Execution{Outcome: Unchanged(), Diff: []planmodel.RecordDiff{}}, fmt.Errorf("%w; no write sent", err)
	}
	return s.executeSteps(ctx, change, steps, s.update)
}

// ExecuteStored runs one step whose person references the caller has checked,
// under change. An update is guarded by current, the record the caller has
// just read under this session with resource.StoredVersion; invocation caches
// and saved snapshots cannot be substituted for it. A creation has no current
// record.
func (s *Session) ExecuteStored(ctx context.Context, change Change, step Step, current resource.Version) (Execution, error) {
	return s.executeSteps(ctx, change, []Step{step}, func(ctx context.Context, change Change, step Step) (Execution, error) {
		return s.updateFromStored(ctx, change, step, current)
	})
}

// executeSteps checks that change covers one send per step and every
// original, then sends the steps in order, each update through updater.
func (s *Session) executeSteps(ctx context.Context, change Change, steps []Step, updater func(context.Context, Change, Step) (Execution, error)) (Execution, error) {
	result := Execution{Outcome: Unchanged(), Diff: []planmodel.RecordDiff{}}
	if err := change.covers(len(steps)); err != nil {
		return result, err
	}
	steps = slices.Clone(steps)
	if err := checkPlanOriginals(ctx, s.client, steps); err != nil {
		return result, err
	}
	indexes := effectIndex{}
	pending := pendingPersonSteps(steps)
	var failed int
	var failure error
	for i, step := range steps {
		if err := ctx.Err(); err != nil {
			failed, failure = i, err
			break
		}
		observe.Emit(ctx, observe.Event{Kind: "progress", Message: fmt.Sprintf("Step %d/%d: %s", i+1, len(steps), step.label())})
		current, err := s.dispatchStep(ctx, change, step, updater)
		current = recordUnknownEffect(step, current, err)
		for _, effect := range current.Effects {
			result.Effects = indexes.add(result.Effects, effect)
		}
		if c := current.Outcome.DiffComplete; c != nil && (result.Outcome.DiffComplete == nil || !*c) {
			result.Outcome.DiffComplete = c
		}
		if err != nil {
			failed, failure = i, err
			break
		}
		result.Records = append(result.Records, current.Records[0])
		if err := pending.rebase(steps, i+1, current.Effects); err != nil {
			failed, failure = i+1, fmt.Errorf("cannot prepare the remaining writes after the stored native effects: %w", err)
			break
		}
		observe.Emit(ctx, observe.Event{Kind: "progress", Message: fmt.Sprintf("Step %d/%d stored", i+1, len(steps))})
	}
	complete := result.Outcome.DiffComplete
	result.Outcome, result.Diff = EffectResults(result.Effects)
	result.Outcome.DiffComplete = complete
	if failure != nil {
		return failedExecution(steps, result, failed, failure)
	}
	return result, nil
}

// checkPlanOriginals checks every original before the first write. Plans are
// built before the write lock is acquired, so a stale later record must not
// stop the plan after an earlier write. The first write is checked again at
// dispatch, before anything is sent; a record already touched by an earlier
// step is checked when it is reached.
func checkPlanOriginals(ctx context.Context, client *gramps.Client, steps []Step) error {
	if len(steps) < 2 {
		return nil
	}
	seen := map[resource.Reference]bool{}
	groups := map[resource.Type][]Step{}
	var order []resource.Type
	for i, step := range steps {
		ref := resource.Reference{Type: step.Type, Handle: step.After.Str("handle")}
		if i > 0 && step.Before != nil && !seen[ref] {
			if len(groups[step.Type]) == 0 {
				order = append(order, step.Type)
			}
			groups[step.Type] = append(groups[step.Type], step)
		}
		seen[ref] = true
	}
	// Group only the preflight. Each PUT still obtains its own fresh ETag.
	for _, kind := range order {
		if err := checkOriginalGroup(ctx, client, groups[kind]); err != nil {
			return fmt.Errorf("cannot execute plan: %w; no write sent", err)
		}
	}
	return nil
}

func (s *Session) dispatchStep(ctx context.Context, change Change, step Step, updater func(context.Context, Change, Step) (Execution, error)) (Execution, error) {
	if step.Before == nil {
		return s.create(ctx, change, step)
	}
	return updater(ctx, change, step)
}

// recordUnknownEffect records an uncertain step as an unknown effect with its
// planned states. An uncertain family write also leaves its members' native
// link maintenance unknown.
func recordUnknownEffect(step Step, current Execution, err error) Execution {
	var unknown *uncertainError
	if !errors.As(err, &unknown) {
		return current
	}
	current.Effects = append(current.Effects, planmodel.RecordEffect{Type: step.Type, Handle: step.After.Str("handle"), Before: step.Before, After: step.After, Unknown: true})
	complete := false
	current.Outcome.DiffComplete = &complete
	return current
}

func planError(steps []Step, failed int, err error) error {
	if len(steps) == 1 {
		return err
	}
	labels := func(steps []Step) string {
		var out []string
		for _, step := range steps {
			out = append(out, step.label())
		}
		return strings.Join(out, "; ")
	}
	message := fmt.Sprintf("step %d of %d, %s, failed", failed+1, len(steps), steps[failed].label())
	progress := ""
	if failed > 0 {
		progress += ". Completed: " + labels(steps[:failed])
	}
	if failed+1 < len(steps) {
		progress += ". Not started: " + labels(steps[failed+1:])
	}
	return fmt.Errorf("%s: %w%s", message, err, progress)
}

// verificationTimeout bounds the work that continues after an interrupt.
const verificationTimeout = 2 * time.Minute

// VerificationContext keeps resolving a dispatch that may have committed when
// the caller is interrupted, so its response is recorded (or the record is
// read to resolve a lost response) rather than left uncertain. It retains the
// caller's values and is bounded so an unresponsive server cannot hold the
// write lock indefinitely.
func VerificationContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), verificationTimeout)
}

func (s *Session) create(ctx context.Context, change Change, step Step) (Execution, error) {
	t, record := step.Type, step.After
	handle := record.Str("handle")
	body, err := resource.Encode(record)
	if err != nil {
		return Execution{}, err
	}
	observe.Emit(ctx, observe.Event{Kind: observe.RecordCreation, Total: 1})
	response, err := s.Send(ctx, change, gramps.Request{Method: "POST", Path: t.Name + "/", Body: body})
	if err != nil {
		if !MayHaveCommitted(err) {
			return Execution{}, fmt.Errorf("creating %s with handle %s was rejected: %w", t.Singular, handle, err)
		}
		return resolveLostWrite(ctx, s.client, step, err)
	}
	return trustedResponse(ctx, s.client, step, response.Body)
}

// trustedResponse records a typed write's transaction, resolving an unusable
// response like a lost one.
func trustedResponse(ctx context.Context, client *gramps.Client, step Step, body []byte) (Execution, error) {
	result, err := trustMutation(step, body)
	if err != nil {
		return resolveLostWrite(ctx, client, step, err)
	}
	return result, nil
}

// update retains the fresh complete-record guard before dispatching an update.
func (s *Session) update(ctx context.Context, change Change, step Step) (Execution, error) {
	current, err := resource.StoredVersion(ctx, s.client, step.Type, step.After.Str("handle"))
	if err != nil {
		return Execution{}, fmt.Errorf("cannot check %s %s before updating: %w", step.Type.Singular, step.After.Str("handle"), err)
	}
	return s.updateFromStored(ctx, change, step, current)
}

// updateFromStored sends an update guarded by current, read immediately before.
// The full comparison binds the update to the reviewed original, which may be
// older than current; If-Match binds it to current, so the server refuses it
// if another client changes the record after that read.
func (s *Session) updateFromStored(ctx context.Context, change Change, step Step, current resource.Version) (Execution, error) {
	if step.After.Str("handle") != step.Before.Str("handle") {
		return Execution{}, errors.New("an update needs the original and current records with the same handle")
	}
	if err := checkUnchanged(step.Type, step.Before, current.Record); err != nil {
		return Execution{}, fmt.Errorf("%w; this write was not sent", err)
	}
	body, err := resource.Encode(step.After)
	if err != nil {
		return Execution{}, err
	}
	request := gramps.Request{Method: "PUT", Path: step.Type.Name + "/" + url.PathEscape(step.After.Str("handle")), Body: body, IfMatch: current.ETag}
	if step.Type == resource.People {
		if err := CheckPersonWrite(ctx, resource.NewLookup(s.client), step.After); err != nil {
			return Execution{}, err
		}
	}
	response, err := s.Send(ctx, change, request)
	var apiErr *gramps.APIError
	switch {
	case err == nil:
		return trustedResponse(ctx, s.client, step, response.Body)
	case MayHaveCommitted(err):
		return resolveLostWrite(ctx, s.client, step, err)
	case errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusPreconditionFailed:
		return Execution{}, fault.StaleReview(fmt.Errorf("%s %s (handle %s) changed since it was read; the server refused the update: %w", step.Type.Singular, step.Before.Str("gramps_id"), step.After.Str("handle"), err))
	}
	return Execution{}, err
}
