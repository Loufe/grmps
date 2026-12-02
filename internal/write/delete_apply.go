package write

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
)

// DeleteRecord refuses incoming references and checks the entire original
// again. The native transaction response records the deletion and every
// related cleanup.
func (s *Session) DeleteRecord(ctx context.Context, change Change, kind resource.Type, before resource.Object) (result Result, err error) {
	defer func() {
		if err != nil {
			result.Outcome = FailureOutcome(err)
		}
	}()
	handle := before.Str("handle")
	current, err := resource.Stored(ctx, s.client, kind, handle)
	if err != nil {
		return Result{}, err
	}
	if err := checkUnchanged(kind, before, current); err != nil {
		return Result{}, fmt.Errorf("%w; this deletion was not sent", err)
	}
	incoming, err := resource.Incoming(ctx, s.client, kind, handle)
	if err != nil {
		return Result{}, err
	}
	if len(incoming) > 0 {
		return Result{}, fmt.Errorf("%s %s has %d incoming records; unlink them before deletion", kind.Singular, handle, len(incoming))
	}
	effects, complete, err := s.sendDelete(ctx, change, kind, before, nil)
	if err != nil {
		return Result{}, err
	}
	return deleteResult(kind, before, effects, complete), nil
}

// deleteUnlinked deletes a note and lets the server remove it from the
// candidate's owners. owners holds each owner's expected state by type and
// handle and follows it through the batch, so an owner of several notes is
// compared with the state the previous deletion left. Under the lock the note,
// its referrers and every owner must match; the native transaction must
// record the deletion and each owner losing only that note.
func (s *Session) deleteUnlinked(ctx context.Context, change Change, kind resource.Type, candidate DeleteCandidate, owners map[string]resource.Object) (result Result, err error) {
	client := s.client
	defer func() {
		if err != nil {
			result.Outcome = FailureOutcome(err)
		}
	}()
	before := candidate.Record
	handle := before.Str("handle")
	current, err := resource.Stored(ctx, client, kind, handle)
	if err != nil {
		return Result{}, err
	}
	if err := checkUnchanged(kind, before, current); err != nil {
		return Result{}, fmt.Errorf("%w; this deletion was not sent", err)
	}
	planned, err := plannedOwners(ctx, client, kind, candidate, owners)
	if err != nil {
		return Result{}, fmt.Errorf("%w; this deletion was not sent", err)
	}
	effects, complete, err := s.sendDelete(ctx, change, kind, before, func(ctx context.Context) ([]planmodel.RecordEffect, error) {
		return readUnlinkedOwners(ctx, client, handle, planned, owners)
	})
	if err != nil {
		return Result{}, err
	}
	if !complete {
		return deleteResult(kind, before, effects, false), nil
	}
	if err := checkUnlinkedEffects(kind, handle, planned, effects); err != nil {
		recovery := "Inspect with " + output.Command(kind.Name+" get", nil, handle) + ", then its owners and history list, before another deletion"
		return Result{}, Unknown(kind, before, recovery, fmt.Errorf("the deletion was committed, but %w", err))
	}
	for _, effect := range effects {
		if effect.Type == kind {
			continue
		}
		key := effect.Type.Singular + "/" + effect.Handle
		next, err := resource.WithoutListReferences(owners[key], resource.Notes, handle)
		if err != nil {
			return Result{}, err
		}
		next["change"] = effect.After["change"]
		owners[key] = next
	}
	return deleteResult(kind, before, effects, true), nil
}

// plannedOwners checks the candidate's current referrers and owners against
// their expected states and returns the owners' keys.
func plannedOwners(ctx context.Context, client *gramps.Client, kind resource.Type, candidate DeleteCandidate, owners map[string]resource.Object) ([]string, error) {
	handle := candidate.Record.Str("handle")
	incoming, err := resource.Incoming(ctx, client, kind, handle)
	if err != nil {
		return nil, err
	}
	planned, live := []string{}, []string{}
	for _, owner := range candidate.Incoming {
		planned = append(planned, deleteOwnerKey(owner))
	}
	for _, ref := range incoming {
		live = append(live, ref.Type.Singular+"/"+ref.Handle)
	}
	slices.Sort(planned)
	slices.Sort(live)
	if !slices.Equal(planned, live) {
		return nil, fault.StaleReview(fmt.Errorf("the records referring to %s %s changed since review", kind.Singular, candidate.Record.Str("gramps_id")))
	}
	for _, owner := range candidate.Incoming {
		ownerKind, _ := resource.Find(owner.Type)
		current, err := resource.Stored(ctx, client, ownerKind, owner.Handle)
		if err != nil {
			return nil, err
		}
		if err := checkUnchanged(ownerKind, owners[deleteOwnerKey(owner)], current); err != nil {
			return nil, err
		}
	}
	return planned, nil
}

// checkUnlinkedEffects requires exactly the note's deletion and one update per
// planned owner, each removing only the note. Transaction states encode some
// values differently from record reads, so each update is compared with its
// own old state.
func checkUnlinkedEffects(kind resource.Type, handle string, planned []string, effects []planmodel.RecordEffect) error {
	if len(effects) != len(planned)+1 {
		return fmt.Errorf("the server reported %d changed records, not the note and its %d owners", len(effects), len(planned))
	}
	for _, effect := range effects {
		if effect.Type == kind && effect.Handle == handle {
			continue
		}
		key := effect.Type.Singular + "/" + effect.Handle
		if !slices.Contains(planned, key) || effect.Before == nil || effect.After == nil {
			return fmt.Errorf("the server also changed %s, which was not planned", key)
		}
		if err := checkUnlinked(effect.Type, key, effect.Before, effect.After, handle); err != nil {
			return err
		}
	}
	return nil
}

// readUnlinkedOwners reads each planned owner after its note is gone and
// reports the owner updates, which must remove only the note.
func readUnlinkedOwners(ctx context.Context, client *gramps.Client, handle string, planned []string, owners map[string]resource.Object) ([]planmodel.RecordEffect, error) {
	effects := []planmodel.RecordEffect{}
	for _, key := range planned {
		name, ownerHandle, _ := strings.Cut(key, "/")
		ownerKind, _ := resource.Find(name)
		current, err := resource.Stored(ctx, client, ownerKind, ownerHandle)
		if err != nil {
			return nil, err
		}
		if err := checkUnlinked(ownerKind, key, owners[key], current, handle); err != nil {
			return nil, err
		}
		effects = append(effects, planmodel.RecordEffect{Type: ownerKind, Handle: ownerHandle, Before: owners[key], After: current})
		owners[key] = current
	}
	return effects, nil
}

// checkUnlinked requires after to be expected with handle's note references
// removed, apart from the change stamp; both must use the same encoding.
func checkUnlinked(owner resource.Type, key string, expected, after resource.Object, handle string) error {
	want, err := resource.WithoutListReferences(expected, resource.Notes, handle)
	if err != nil {
		return err
	}
	field, err := SnapshotDifference(want, after, true)
	if err != nil {
		return err
	}
	if field != "" {
		return fmt.Errorf("%s changed beyond losing the note (field %s)", key, owner.Kind().FieldLabel(field))
	}
	return nil
}

// deletionEffects reads a deletion's native transaction, which must record
// the target's deletion.
func deletionEffects(kind resource.Type, before resource.Object, body []byte) ([]planmodel.RecordEffect, error) {
	effects, err := TransactionEffects(body)
	if err != nil {
		return nil, err
	}
	deleted := false
	for _, effect := range effects {
		if effect.Type == kind && effect.Handle == before.Str("handle") {
			deleted = effect.Before != nil && effect.After == nil
		}
	}
	if !deleted {
		return nil, fmt.Errorf("native transaction does not record deletion of %s/%s", kind.Name, before.Str("handle"))
	}
	return effects, nil
}

// sendDelete dispatches a deletion and returns its effects. A usable response
// is the native transaction, complete with the server's reference cleanups
// (pinned gramps-web-api api/resources/delete.py:574-581). A lost or
// unusable one is resolved by reading: absence means the record was deleted.
// related, when set, then reads the deletion's expected cleanups; otherwise
// they are unknown.
func (s *Session) sendDelete(ctx context.Context, change Change, kind resource.Type, before resource.Object, related func(context.Context) ([]planmodel.RecordEffect, error)) (effects []planmodel.RecordEffect, complete bool, err error) {
	handle := before.Str("handle")
	response, err := s.Send(ctx, change, gramps.Request{Method: "DELETE", Path: kind.Name + "/" + url.PathEscape(handle)})
	if err != nil {
		err = fmt.Errorf("delete %s %s failed: %w", kind.Singular, handle, err)
		if !MayHaveCommitted(err) {
			return nil, false, Rejected(fmt.Errorf("%w; inspect before retrying", err))
		}
	} else if effects, err = deletionEffects(kind, before, response.Body); err == nil {
		return effects, true, nil
	}
	effects = []planmodel.RecordEffect{{Type: kind, Handle: handle, Before: before}}
	unknown := func(err error) error {
		return Unknown(kind, before, "Inspect with "+output.Command(kind.Name+" get", nil, handle)+" and history list for related changes before retrying deletion", err)
	}
	err = ResolveLost(ctx, err, unknown, func(ctx context.Context) (bool, bool, error) {
		current, err := resource.Stored(ctx, s.client, kind, handle)
		switch {
		case err == nil:
			return checkUnchanged(kind, before, current) == nil, false, nil
		case !resource.IsNotFound(err):
			return false, false, err
		case related != nil:
			owners, err := related(ctx)
			if err != nil {
				return false, false, fmt.Errorf("%s %s was deleted, but %w", kind.Singular, handle, err)
			}
			effects = append(effects, owners...)
		}
		return false, true, nil
	})
	return effects, false, err
}

func deleteResult(kind resource.Type, before resource.Object, effects []planmodel.RecordEffect, complete bool) Result {
	outcome, diff := EffectResults(effects)
	for i, record := range outcome.Affected {
		if record.GrampsID == "" && record.Type == kind.Singular && record.Handle == before.Str("handle") {
			outcome.Affected[i].GrampsID = before.Str("gramps_id")
		}
	}
	outcome.DiffComplete = &complete
	outcome.Outcome = planmodel.Deleted
	return Result{Value: resource.RefOf(kind, before), Outcome: outcome, Diff: diff}
}
