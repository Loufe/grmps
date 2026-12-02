package importplan

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
)

// LinkCorrection is a proposal, never an absence-based deletion. Exact review
// keys opt into its displayed effect; native records and evidence survive.
type LinkCorrection struct {
	Key           string          `json:"key"`
	Kind          string          `json:"kind"`
	Owner         string          `json:"owner"`
	OwnerHandle   string          `json:"owner_handle"`
	Target        string          `json:"target,omitempty"`
	TargetHandle  string          `json:"target_handle,omitempty"`
	Field         string          `json:"field,omitempty"`
	Before        resource.Object `json:"before"`
	After         resource.Object `json:"after,omitempty"`
	ClearsPrimary []string        `json:"clears_primary,omitempty"`
	Blocked       string          `json:"blocked,omitempty"`
	ownerSnapshot resource.Object
	ownedEvents   map[string]bool
}

func (c Comparison) validateCorrections(keys []string) error {
	seen := map[string]bool{}
	for _, key := range keys {
		if seen[key] {
			return fmt.Errorf("duplicate link correction %q", key)
		}
		seen[key] = true
		index := slices.IndexFunc(c.LinkCorrections, func(candidate LinkCorrection) bool { return candidate.Key == key })
		if index < 0 {
			return fmt.Errorf("unknown link correction %q; review comparison.link_corrections and copy an exact key", key)
		}
		if c.LinkCorrections[index].Blocked != "" {
			return fmt.Errorf("link correction %s blocked: %s", key, c.LinkCorrections[index].Blocked)
		}
	}
	if len(keys) > 0 && !c.Complete {
		return fmt.Errorf("link corrections require a complete source comparison")
	}
	return nil
}

func selectedEvent(record resource.Object, kind string) string {
	index, err := strconv.Atoi(record.Str(kind + "_ref_index"))
	refs := resource.List(record["event_ref_list"])
	if err != nil || index < 0 || index >= len(refs) {
		return ""
	}
	return refs[index].Str("ref")
}
func nativeLink(record resource.Object, field, handle, role string) (resource.Object, int) {
	var result resource.Object
	count := 0
	for _, link := range resource.List(record[field]) {
		if link.Str("ref") == handle && (role == "" || link.Str("role") == role) {
			result = link
			count++
		}
	}
	return result, count
}
func equalValue(a, b any) bool {
	return len(resource.Changes(resource.Object{"value": a}, resource.Object{"value": b})) == 0
}

// sourceRelation returns a child link's Gramps relationship to the father
// (frel) or mother (mrel), and whether its meaning is known. A child link
// without typed relationships is a birth child.
func sourceRelation(link collection.Link, field string) (string, bool) {
	if link.Child == nil {
		return "Birth", true
	}
	relation := link.Child.Father
	if field == "mrel" {
		relation = link.Child.Mother
	}
	return relation.Type, !relation.Unmapped
}

func (p *sourceComparison) linkCorrections(b collection.Bundle, live map[string]resource.Object) []LinkCorrection {
	corrections := []LinkCorrection{}
	selected := map[string]bool{}
	for _, ref := range b.Selected {
		selected[ref] = true
	}
	for _, owner := range p.current.Records {
		match := p.matches[owner.Ref]
		oldRef := p.pairs[owner.Ref]
		prior := p.oldTargets[oldRef]
		current := live[owner.Kind+"/"+match.Ref]
		if !p.strong[owner.Ref] || match.Action != ActionExisting || match.Boundary || prior.Handle != match.Ref || current == nil || (owner.Kind != "person" && owner.Kind != "family") || (owner.Kind == "person" && !selected[owner.Ref]) {
			continue
		}
		incoming := p.current.Outgoing(owner.Ref)
		ownedEvents := map[string]bool{}
		for _, link := range p.old.Outgoing(oldRef) {
			if link.Kind == "event" {
				ownedEvents[p.oldTargets[link.To].Handle] = true
			}
		}
		base := func(kind, key, target string) LinkCorrection {
			c := LinkCorrection{Key: key, Kind: kind, Owner: owner.Ref, OwnerHandle: match.Ref, Target: target, TargetHandle: p.oldTargets[target].Handle, ownerSnapshot: current, ownedEvents: ownedEvents}
			if len(b.Selection.Exclude) > 0 {
				c.Blocked = "excluded people can hide source links; re-extract without exclusions before reviewing a correction"
			}
			return c
		}
		for _, oldLink := range p.old.Outgoing(oldRef) {
			target := p.oldTargets[oldLink.To]
			if target.Handle == "" {
				continue
			}
			same := slices.IndexFunc(incoming, func(l collection.Link) bool {
				endpoint := p.matches[l.To]
				return l.Kind == oldLink.Kind && p.token(p.current, l.To) == p.token(p.old, oldLink.To) && (p.strong[l.To] || endpoint.Action == ActionExisting && endpoint.Ref == target.Handle)
			})
			var c LinkCorrection
			proposed := false
			switch oldLink.Kind {
			case "event":
				if same < 0 {
					c, proposed = eventCorrection(base("event", "remove_event:"+owner.Ref+":"+oldLink.To, oldLink.To), prior.Snapshot, current, target, live["event/"+target.Handle])
				}
			case "father", "mother":
				if same < 0 && owner.Kind == "family" {
					c, proposed = p.parentCorrection(base("parent", "set_"+oldLink.Kind+":"+owner.Ref, oldLink.To), oldLink.Kind, incoming, prior.Snapshot, current, target.Handle)
				}
			case "child":
				if owner.Kind == "family" {
					var incomingLink *collection.Link
					if same >= 0 {
						incomingLink = &incoming[same]
					}
					c, proposed = p.childCorrection(base("child", "remove_child:"+owner.Ref+":"+oldLink.To, oldLink.To), oldLink, incomingLink, selected, prior.Snapshot, current, target.Handle)
				}
			}
			if proposed {
				corrections = append(corrections, c)
			}
		}
	}
	slices.SortFunc(corrections, func(a, b LinkCorrection) int { return strings.Compare(a.Key, b.Key) })
	return corrections
}

// eventCorrection proposes removing an owner's primary reference to a source
// event that is no longer linked, blocked by intervening native edits.
func eventCorrection(c LinkCorrection, prior, current resource.Object, target PreviousTarget, event resource.Object) (LinkCorrection, bool) {
	before, n := nativeLink(prior, "event_ref_list", target.Handle, "Primary")
	actual, m := nativeLink(current, "event_ref_list", target.Handle, "Primary")
	if m == 0 {
		return c, false
	}
	c.Before = before
	if n != 1 || m != 1 || !equalValue(before, actual) {
		c.Blocked = "the native event reference is ambiguous or has been manually changed"
	}
	for _, field := range []string{"type", "date", "place", "description", "private"} {
		if event == nil || !equalValue(target.Snapshot[field], event[field]) {
			c.Blocked = "the linked event's facts have been manually changed"
			break
		}
	}
	for _, kind := range []string{"birth", "death"} {
		was, now := selectedEvent(prior, kind), selectedEvent(current, kind)
		if (was == target.Handle) != (now == target.Handle) {
			c.Blocked = "this event's primary selection has been manually changed"
		}
		if now == target.Handle {
			c.ClearsPrimary = append(c.ClearsPrimary, kind)
			if !equalValue(prior["event_ref_list"], current["event_ref_list"]) {
				c.Blocked = "clearing this primary could change intervening event-reference edits"
			}
		}
	}
	return c, true
}

// parentCorrection proposes setting a family's father or mother to the
// incoming parent, or clearing it when the source no longer has one.
func (p *sourceComparison) parentCorrection(c LinkCorrection, parent string, incoming []collection.Link, prior, current resource.Object, target string) (LinkCorrection, bool) {
	field := parent + "_handle"
	c.Field = field
	c.Before = resource.Object{field: prior.Str(field)}
	c.After = resource.Object{field: ""}
	for _, link := range incoming {
		if link.Kind != parent {
			continue
		}
		endpoint := p.matches[link.To]
		switch endpoint.Action {
		case ActionExisting:
			c.After[field] = endpoint.Ref
		case ActionCreate:
			c.After[field] = "$" + OperationKey(link.To)
		default:
			c.Blocked = "the incoming parent identity is omitted or unresolved"
		}
	}
	if current.Str(field) == c.After.Str(field) {
		return c, false
	}
	if prior.Str(field) != target {
		c.Blocked = "the previous native parent does not match the source-owned parent"
	}
	if current.Str(field) != prior.Str(field) {
		c.Blocked = "the parent position has been manually changed"
	}
	return c, true
}

// childCorrection proposes removing a child the source no longer links, or
// changing the relationships of a child still linked as incomingLink.
func (p *sourceComparison) childCorrection(c LinkCorrection, oldLink collection.Link, incomingLink *collection.Link, selected map[string]bool, prior, current resource.Object, target string) (LinkCorrection, bool) {
	before, n := nativeLink(prior, "child_ref_list", target, "")
	actual, m := nativeLink(current, "child_ref_list", target, "")
	if m == 0 {
		return c, false
	}
	c.Before = before
	if n != 1 || m != 1 || !equalValue(before, actual) {
		c.Blocked = "the child reference is ambiguous or has been manually changed"
	}
	if incomingLink == nil {
		if newRef := p.reverse[oldLink.To]; newRef == "" || !selected[newRef] {
			c.Blocked = "this child is outside the comparable person selection; absence cannot establish a removed link"
		}
		return c, true
	}
	patch := resource.Object{}
	for _, field := range []string{"frel", "mrel"} {
		oldValue, oldKnown := sourceRelation(oldLink, field)
		newValue, newKnown := sourceRelation(*incomingLink, field)
		if oldValue == newValue {
			continue
		}
		patch[field] = newValue
		if !oldKnown || !newKnown {
			c.Blocked = "unknown source relationship codes require an independently verified typed correction"
		}
		if before.Str(field) != oldValue {
			c.Blocked = "the previous native relationship differs from the source; preserve that manual decision"
		}
	}
	if len(patch) == 0 {
		return c, false
	}
	c.Kind = "relationship"
	c.Key = "set_child_relationship:" + c.Owner + ":" + incomingLink.To
	c.After = patch
	if !equalValue(actual, before) {
		c.Blocked = "the child relationship or its evidence has been manually changed"
	}
	return c, true
}

// CorrectionEffect is what one selected link correction changes in its owner's planned record and, for a family, whose membership it changes.
type CorrectionEffect struct {
	Key         string                   `json:"key"`
	Type        string                   `json:"type"`
	Changes     []resource.Object        `json:"changes"`
	Memberships []planmodel.FamilyPerson `json:"memberships,omitzero"`
}

// ComposeCorrections composes selected effects into the prepared snapshots and
// native family phase. The write workflow validates the composed reconciliation
// before applying limits or publishing a plan.
func (p Prepared) ComposeCorrections(ctx context.Context, client *gramps.Client, plan *planmodel.Reconciliation) ([]CorrectionEffect, error) {
	effects := []CorrectionEffect{}
	if len(p.Corrections) == 0 {
		return effects, nil
	}
	lookup, err := plannedLookup(client, plan)
	if err != nil {
		return nil, err
	}
	demoted := map[string]bool{}
	for _, c := range p.Corrections {
		if c.Blocked != "" {
			return nil, fmt.Errorf("link correction %s blocked: %s", c.Key, c.Blocked)
		}
		kind := resource.Families
		if c.Kind == "event" && strings.HasPrefix(c.Owner, "person:") {
			kind = resource.People
		}
		index := plan.StepIndex(kind, c.OwnerHandle)
		combined := c.ownerSnapshot
		if index >= 0 {
			if !sameSnapshot(plan.Steps[index].Before, c.ownerSnapshot) {
				return nil, fault.Conflict(errors.New("correction owner changed during preparation"))
			}
			combined = plan.Steps[index].After
		}
		var effect CorrectionEffect
		if c.Kind == "event" {
			effect, err = composeEventCorrection(ctx, lookup, plan, c, kind, index, combined, demoted)
		} else {
			effect, err = composeFamilyCorrection(ctx, client, plan, c, combined)
		}
		if err != nil {
			return nil, err
		}
		effects = append(effects, effect)
	}
	originals, err := lookup.Originals()
	if err != nil {
		return nil, err
	}
	plan.AddGuards(originals...)
	return effects, nil
}

// plannedLookup reads the plan's planned records and guards in place of live
// records, recording the originals of any further reads.
func plannedLookup(client *gramps.Client, plan *planmodel.Reconciliation) (*resource.Lookup, error) {
	lookup := resource.NewPlanningLookup(client)
	for _, step := range plan.Steps {
		if err := lookup.Remember(step.Type, step.After); err != nil {
			return nil, err
		}
	}
	for _, guard := range plan.Guards {
		if plan.StepIndex(guard.Type, guard.Record.Str("handle")) >= 0 {
			continue
		}
		if err := lookup.Remember(guard.Type, guard.Record); err != nil {
			return nil, err
		}
	}
	return lookup, nil
}

// composeEventCorrection detaches the event from its owner's planned state,
// clearing selected primaries, and plans the owner update at step index or
// as a new step.
func composeEventCorrection(ctx context.Context, lookup *resource.Lookup, plan *planmodel.Reconciliation, c LinkCorrection, kind resource.Type, index int, combined resource.Object, demoted map[string]bool) (CorrectionEffect, error) {
	original := c.ownerSnapshot
	after, err := resource.Clone(combined)
	if err != nil {
		return CorrectionEffect{}, err
	}
	role := "Primary"
	if demoted[c.OwnerHandle+"/"+c.TargetHandle] {
		role = "Unknown"
	}
	if err := resource.DetachEvent(after, c.TargetHandle, role, false, true); err != nil {
		return CorrectionEffect{}, err
	}
	for _, primary := range c.ClearsPrimary {
		events := map[string]resource.Object{}
		for _, ref := range resource.List(after["event_ref_list"]) {
			if ref.Str("role") != "Primary" {
				continue
			}
			event, err := lookup.ByHandle(ctx, resource.Events, ref.Str("ref"))
			if err != nil {
				return CorrectionEffect{}, err
			}
			events[ref.Str("ref")] = event
			if collection.VitalKind(event.Str("type")) == primary {
				_, existed := nativeLink(original, "event_ref_list", ref.Str("ref"), "Primary")
				if existed > 0 && !c.ownedEvents[ref.Str("ref")] {
					return CorrectionEffect{}, fmt.Errorf("correction %s would demote an outside-only primary reference; review it with a dedicated event command", c.Key)
				}
			}
		}
		for _, ref := range resource.List(after["event_ref_list"]) {
			if ref.Str("role") == "Primary" && collection.VitalKind(events[ref.Str("ref")].Str("type")) == primary {
				demoted[c.OwnerHandle+"/"+ref.Str("ref")] = true
			}
		}
		if err := resource.ClearPrimaryEvent(after, primary, events); err != nil {
			return CorrectionEffect{}, err
		}
	}
	if index < 0 {
		plan.Steps = append(plan.Steps, planmodel.SavedStep{Type: kind, Before: original, After: after})
		plan.RemoveGuard(kind, c.OwnerHandle)
	} else {
		plan.Steps[index].After = after
	}
	if err := lookup.Remember(kind, after); err != nil {
		return CorrectionEffect{}, err
	}
	return CorrectionEffect{Key: c.Key, Type: kind.Singular, Changes: resource.Changes(combined, after)}, nil
}

// composeFamilyCorrection applies a parent, child or relationship correction
// to the family phase and guards every person whose membership it changes.
func composeFamilyCorrection(ctx context.Context, client *gramps.Client, plan *planmodel.Reconciliation, c LinkCorrection, combined resource.Object) (CorrectionEffect, error) {
	familyIndex := plan.FamilyIndex(c.OwnerHandle)
	if familyIndex < 0 {
		before, err := resource.Clone(combined)
		if err != nil {
			return CorrectionEffect{}, err
		}
		after, err := resource.Clone(combined)
		if err != nil {
			return CorrectionEffect{}, err
		}
		plan.Families = append(plan.Families, planmodel.SavedFamily{Before: before, After: after})
		familyIndex = len(plan.Families) - 1
	}
	family := &plan.Families[familyIndex]
	before, err := resource.Clone(family.After)
	if err != nil {
		return CorrectionEffect{}, err
	}
	after, err := resource.Clone(family.After)
	if err != nil {
		return CorrectionEffect{}, err
	}
	switch c.Kind {
	case "parent":
		value := c.After.Str(c.Field)
		if key, ok := strings.CutPrefix(value, "$"); ok {
			result, found := plan.Results[key]
			if !found || result.Type != "person" {
				return CorrectionEffect{}, fmt.Errorf("unresolved corrected parent %s", value)
			}
			value = result.Handle
		}
		after[c.Field] = value
	case "child":
		if err := resource.EditChild(after, "remove", resource.Object{"ref": c.TargetHandle}, nil); err != nil {
			return CorrectionEffect{}, err
		}
	case "relationship":
		if err := resource.EditChild(after, "replace", resource.Object{"ref": c.TargetHandle}, c.After); err != nil {
			return CorrectionEffect{}, err
		}
	default:
		return CorrectionEffect{}, fmt.Errorf("unknown link correction kind %s", c.Kind)
	}
	if err := resource.ValidateFamilyParents(after); err != nil {
		return CorrectionEffect{}, err
	}
	family.After = after
	family.People = planmodel.FamilyMembershipTargets(family.Before, after)
	for _, person := range family.People {
		if plan.Covers(resource.People, person.Handle) {
			continue
		}
		stored, err := resource.Stored(ctx, client, resource.People, person.Handle)
		if err != nil {
			return CorrectionEffect{}, err
		}
		plan.Guards = append(plan.Guards, resource.RecordSnapshot{Type: resource.People, Record: stored})
	}
	return CorrectionEffect{Key: c.Key, Type: resource.Families.Singular, Changes: resource.Changes(before, after), Memberships: family.People}, nil
}
