package write

import (
	"context"
	"fmt"
	"slices"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
)

// RequireEventEffectVisibility rejects filtered backlink reads when a workflow
// must bound a native effect count. The server forbids private-proxy writes too
// (pinned gramps-web-api api/util.py:353-395), but preparation and later account
// changes still need an explicit complete-visibility check.
func RequireEventEffectVisibility(ctx context.Context, client *gramps.Client) error {
	identity, err := endpoint.AdminIdentity(ctx, client)
	if err != nil {
		return fmt.Errorf("cannot prove complete event-effect visibility for --max-record-changes: %w", err)
	}
	if !identity.Has("ViewPrivate") {
		return &gramps.PermissionError{Message: "--max-record-changes for event-type edits requires ViewPrivate permission; filtered backlinks cannot bound native effects"}
	}
	return nil
}

// EventRecordChanges bounds the records an event-type edit may change: the
// event and every person the pinned gramps-web-api api/resources/util.py:1871-1906
// may recommit with new primary indices, which are its Person backlinks.
// Counting the planned person states that reference the event as well keeps
// the bound independent of step order. No typed endpoint accepts an atomic
// effect-count precondition, so this is a client preflight, not a lock
// against concurrent edits from other clients.
func EventRecordChanges(ctx context.Context, client *gramps.Client, event string, planned []planmodel.SavedStep) (int, error) {
	refs, err := resource.Incoming(ctx, client, resource.Events, event)
	if err != nil {
		return 0, fmt.Errorf("bound native effects of event %s: %w", event, err)
	}
	people := map[string]bool{}
	for _, ref := range refs {
		if ref.Type == resource.People {
			people[ref.Handle] = true
		}
	}
	for _, step := range planned {
		if step.Type == resource.People && slices.ContainsFunc(resource.List(step.After["event_ref_list"]), func(ref resource.Object) bool { return ref.Str("ref") == event }) {
			people[step.After.Str("handle")] = true
		}
	}
	return 1 + len(people), nil
}

// DeclareSteps declares the steps' record changes, explicit writes, native
// family maintenance and the bound of each event-type edit, and extra more
// for the workflow's other sends. Without a limit nothing is read to bound
// them, and each step counts once.
func (s *Session) DeclareSteps(ctx context.Context, steps []Step, extra int) (Change, error) {
	if s.limits.MaxRecordChanges == 0 {
		return s.Declare(len(steps) + extra)
	}
	count, planned := extra, make([]planmodel.SavedStep, len(steps))
	for i, step := range steps {
		planned[i] = planmodel.SavedStep{Type: step.Type, Before: step.Before, After: step.After}
		if step.Type == resource.Families {
			count += planmodel.FamilyRecordChanges(step.Before, step.After)
		} else {
			count++
		}
	}
	if !slices.ContainsFunc(planned, planmodel.ChangesEventPrimaries) {
		return s.Declare(count)
	}
	if err := s.checkDeclaration(count); err != nil {
		return Change{}, err
	}
	if err := RequireEventEffectVisibility(ctx, s.client); err != nil {
		return Change{}, err
	}
	for _, step := range planned {
		if planmodel.ChangesEventPrimaries(step) {
			changes, err := EventRecordChanges(ctx, s.client, step.After.Str("handle"), planned)
			if err != nil {
				return Change{}, err
			}
			count += changes - 1
		}
	}
	return s.Declare(count)
}
