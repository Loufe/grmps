package importplan

import (
	"context"
	"fmt"
	"github.com/Loufe/grmps/internal/planmodel"
	"reflect"
	"slices"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
)

type ReuseProposal struct {
	Handle         string            `json:"handle"`
	GrampsID       string            `json:"gramps_id"`
	PreviousSource string            `json:"previous_source"`
	ProposedAction Action            `json:"proposed_action"`
	ReuseAllowed   bool              `json:"reuse_allowed"`
	Reason         string            `json:"reason"`
	Incoming       resource.Object   `json:"incoming"`
	Previous       resource.Object   `json:"previous"`
	Context        resource.Object   `json:"context"`
	Record         resource.Object   `json:"record,omitempty"`
	SourceChanges  []resource.Object `json:"source_changes"`
	TargetChanges  []resource.Object `json:"target_changes"`
	OriginalAgrees *bool             `json:"original_agrees,omitempty"`
}

// An unchanged source association cannot overturn a manually edited or removed
// crop on a previously imported owner. Changed source reference metadata is a
// separate additive claim and still follows ordinary reviewed media linking.
func (p *planner) retainMediaReference(link collection.Link) bool {
	if p.previousCollection == nil || p.previousSources[link.From] == "" || p.previousSources[link.To] == "" {
		return false
	}
	target := p.matches[link.To]
	if target == nil || target.Action != ActionExisting {
		return false
	}
	_, count := nativeLink(p.previousSnapshots[link.From], "media_list", target.Ref, "")
	if count == 0 {
		return false
	}
	metadata := func(link collection.Link) resource.Object {
		value := linkMetadata(link)
		delete(value, "SortOrder")
		copy, _ := resource.Clone(value)
		return copy
	}
	for _, old := range p.previousCollection.Outgoing(p.previousSources[link.From]) {
		if old.Kind == "media" && old.To == p.previousSources[link.To] && reflect.DeepEqual(metadata(old), metadata(link)) {
			return true
		}
	}
	return false
}

// proposeReuse turns structural comparison suggestions into concrete, guarded
// mapping choices. It never changes actions or approves identity. Binary equality
// only qualifies a media proposal already supported by comparison ownership.
func proposeReuse(ctx context.Context, client *gramps.Client, current *collection.Snapshot, mapping *Mapping) error {
	if mapping.Previous == nil || mapping.Comparison == nil {
		return nil
	}
	old, err := mapping.Previous.Bundle.Snapshot()
	if err != nil {
		return err
	}
	targets := map[string]PreviousTarget{}
	for _, target := range mapping.Previous.Targets {
		targets[target.Source] = target
	}
	live := map[string]resource.Object{}
	for _, guard := range mapping.Comparison.Guards {
		live[guard.Type.Singular+"/"+guard.Record.Str("handle")] = guard.Record
	}
	bySource := map[string]Match{}
	for _, match := range mapping.Records {
		bySource[match.Source] = match
	}
	changes := map[string]*SourceChange{}
	for i := range mapping.Comparison.Changes {
		change := &mapping.Comparison.Changes[i]
		if change.State != "source_absent" && change.State != "outside_selection" && change.State != "live_changed" {
			changes[change.Source] = change
		}
	}
	ownedTargets, ownerContexts := []resource.Reference{}, []resource.Object{}
	for i := range mapping.Records {
		match := &mapping.Records[i]
		if slices.Contains([]planmodel.Kind{"person", "family"}, match.Kind) {
			continue
		}
		change := changes[match.Source]
		if change == nil {
			continue
		}
		incoming, err := current.Get(match.Source)
		if err != nil {
			return err
		}
		for pi := range change.Previous {
			candidate := &change.Previous[pi]
			target := targets[candidate.Source]
			if target.Handle == "" {
				continue
			}
			previous, err := old.Get(candidate.Source)
			if err != nil {
				return err
			}
			proposal := ReuseProposal{Handle: target.Handle, PreviousSource: candidate.Source, ProposedAction: ActionExisting, ReuseAllowed: true, Reason: "Prior source identity or ownership context suggests reuse; review source changes and current native evidence before selecting existing with ref.", Incoming: sourceContext(current, *incoming, bySource), Previous: sourceContext(old, *previous, nil), Context: resource.Object{}, SourceChanges: change.SourceChanges, TargetChanges: change.TargetChanges}
			proposal.Record = live[string(target.Kind)+"/"+target.Handle]
			if proposal.Record == nil {
				proposal.ReuseAllowed, proposal.ProposedAction, proposal.Reason = false, ActionCreate, "The prior target is missing; review deliberate recreation or another identity."
			} else {
				proposal.GrampsID = proposal.Record.Str("gramps_id")
				ownedTargets = append(ownedTargets, resource.Reference{Type: target.Kind.Type(), Handle: target.Handle})
				ownerContexts = append(ownerContexts, proposal.Context)
			}
			if match.Kind == "media" {
				before, after := mediaManifest(old, previous.Ref), mediaManifest(current, incoming.Ref)
				proposal.Previous["original"], proposal.Incoming["original"] = before, after
				agrees := before != nil && after != nil && before.SHA256 != "" && before.SHA256 == after.SHA256 && before.Bytes == after.Bytes
				proposal.OriginalAgrees = &agrees
				if !agrees {
					proposal.ReuseAllowed, proposal.ProposedAction, proposal.Reason = false, ActionCreate, "Source original bytes differ or are unverified; reuse cannot replace bytes. Review a separate media record while preserving prior ownership and evidence."
				}
			}
			if match.Kind == "note" && previous.Note.Text != incoming.Note.Text {
				proposal.ReuseAllowed, proposal.ProposedAction, proposal.Reason = false, ActionCreate, "Changed note text requires a separate note to retain both claims; reuse preserves native text."
			}
			if len(candidate.TargetChanges) > 0 {
				proposal.TargetChanges = candidate.TargetChanges
			}
			match.ReuseCandidates = append(match.ReuseCandidates, proposal)
			candidate.Reuse = &proposal
		}
	}
	return attachReuseOwners(ctx, client, ownedTargets, ownerContexts)
}

// attachReuseOwners reads the owners of every live reuse target in one batch.
// Each proposal copy shares its context map, so the owners reach all of them.
func attachReuseOwners(ctx context.Context, client *gramps.Client, targets []resource.Reference, contexts []resource.Object) error {
	owners, err := resource.NewLookup(client).RecordOwnersBatch(ctx, targets, 2)
	if err != nil {
		return err
	}
	for i, target := range targets {
		contexts[i]["owners"] = owners[target.Type.Name+"/"+target.Handle]
	}
	return nil
}

func mediaManifest(snapshot *collection.Snapshot, ref string) *collection.MediaFile {
	if media, ok := snapshot.MediaFile(ref); ok {
		return &media
	}
	return nil
}

func guardReuseContext(ctx context.Context, lookup *resource.Lookup, proposal ReuseProposal) error {
	context, err := resource.Clone(proposal.Context)
	if err != nil {
		return err
	}
	owners, found, err := context.ObjectsField("owners")
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("reuse proposal lacks reviewed ownership context; regenerate the mapping")
	}
	refs := []resource.Reference{}
	for _, owner := range owners {
		kind, ok := resource.Find(owner.Str("type"))
		if !ok {
			return fmt.Errorf("invalid reuse owner type")
		}
		refs = append(refs, resource.Reference{Type: kind, Handle: owner.Str("handle")})
	}
	if err := lookup.BatchReferences(ctx, refs); err != nil {
		return err
	}
	for _, owner := range owners {
		kind, ok := resource.Find(owner.Str("type"))
		if !ok {
			return fmt.Errorf("invalid reuse owner type")
		}
		current, err := lookup.ByHandle(ctx, kind, owner.Str("handle"))
		if err != nil {
			return err
		}
		if !sameSnapshot(owner.Obj("record"), current) {
			return fmt.Errorf("reuse ownership/evidence on %s %s changed after matching; regenerate and review the mapping", kind.Singular, owner.Str("handle"))
		}
	}
	return nil
}
