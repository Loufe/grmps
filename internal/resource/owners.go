package resource

import (
	"context"
	"fmt"
	"maps"
	"net/url"
	"slices"

	"github.com/Loufe/grmps/internal/fault"
)

// RecordOwnersBatch preserves incoming references to every target as native
// records, keyed TYPE/HANDLE. Evidence owners behind citations and event
// participants behind places remain contextual, not inferred identities. Every
// backlink response must be authoritative. It leaves the targets' records in
// the lookup. Each depth level reads fresh authoritative backlinks and owner
// records in bounded batches per type, so requests follow the depth and record
// types rather than the target count.
func (l *Lookup) RecordOwnersBatch(ctx context.Context, targets []Reference, depth int) (map[string][]Object, error) {
	incoming := map[string][]Reference{}
	level := targets
	for remaining := depth; len(level) > 0; remaining-- {
		if err := l.ReadIncoming(ctx, level, incoming); err != nil {
			return nil, err
		}
		// Owners visited further are read with their backlinks at the next level.
		owners, next := []Reference{}, []Reference{}
		for _, target := range level {
			for _, owner := range incoming[target.Type.Name+"/"+target.Handle] {
				if remaining > 0 && ownerTraversed(owner.Type) {
					next = append(next, owner)
				} else {
					owners = append(owners, owner)
				}
			}
		}
		if err := l.BatchReferences(ctx, owners); err != nil {
			return nil, err
		}
		level = next
	}
	result := map[string][]Object{}
	for _, target := range targets {
		key := target.Type.Name + "/" + target.Handle
		if _, done := result[key]; done {
			continue
		}
		owners, err := l.walkOwners(ctx, target, depth, incoming)
		if err != nil {
			return nil, err
		}
		result[key] = owners
	}
	return result, nil
}

func ownerTraversed(kind Type) bool {
	return kind == Citations || kind == Events
}

// walkOwners orders owners depth-first from backlinks and records already read.
func (l *Lookup) walkOwners(ctx context.Context, target Reference, depth int, incoming map[string][]Reference) ([]Object, error) {
	owners := []Object{}
	seen := map[string]bool{target.Type.Name + "/" + target.Handle: true}
	var visit func(Type, string, int, []string) error
	visit = func(kind Type, ref string, remaining int, via []string) error {
		refs, ok := incoming[kind.Name+"/"+ref]
		if !ok {
			return fmt.Errorf("backlinks for %s %s were not read", kind.Singular, ref)
		}
		for _, owner := range refs {
			key := owner.Type.Name + "/" + owner.Handle
			if seen[key] {
				continue
			}
			seen[key] = true
			record, err := l.ByHandle(ctx, owner.Type, owner.Handle)
			if err != nil {
				return err
			}
			locations := ReferenceLocations(record, kind, ref)
			if len(locations) == 0 {
				return fault.Conflict(fmt.Errorf("backlink %s no longer references %s %s; repeat inspection", key, kind.Singular, ref))
			}
			owners = append(owners, Object{"type": owner.Type.Singular, "handle": owner.Handle, "gramps_id": record.Str("gramps_id"), "locations": locations, "via": via, "record": map[string]any(record)})
			if remaining > 0 && ownerTraversed(owner.Type) {
				path := append(append([]string{}, via...), key)
				if err := visit(owner.Type, owner.Handle, remaining-1, path); err != nil {
					return err
				}
			}
		}
		return nil
	}
	err := visit(target.Type, target.Handle, depth, []string{})
	return owners, err
}

// ReadIncoming reads authoritative backlinks fresh in bounded batches. Records
// not yet in the lookup are retained from the same responses, without backlink
// metadata unless the lookup requests it on every read.
func (l *Lookup) ReadIncoming(ctx context.Context, refs []Reference, incoming map[string][]Reference) error {
	groups := map[Type][]string{}
	queued := map[string]bool{}
	for _, ref := range refs {
		if !PathSegment(ref.Handle, ",") {
			return fmt.Errorf("invalid %s handle %q", ref.Type.Singular, ref.Handle)
		}
		key := ref.Type.Name + "/" + ref.Handle
		if _, read := incoming[key]; read || queued[key] {
			continue
		}
		queued[key] = true
		groups[ref.Type] = append(groups[ref.Type], ref.Handle)
	}
	for _, kind := range slices.SortedFunc(maps.Keys(groups), Type.Compare) {
		for chunk := range slices.Chunk(groups[kind], 64) {
			records, err := readHandleChunk(ctx, l.client, kind, chunk, url.Values{"backlinks": {"true"}}, "Read %d %s backlinks in a batch")
			if err != nil {
				return err
			}
			for _, handle := range chunk {
				record := records[handle]
				if record == nil {
					return fmt.Errorf("backlink batch omitted %s %s; it may be missing or private", kind.Singular, handle)
				}
				owners, err := backlinkReferences(kind, record)
				if err != nil {
					return err
				}
				incoming[kind.Name+"/"+handle] = owners
				if l.found[lookupKey{kind, referenceHandle, handle}] != nil {
					continue
				}
				if !l.backlinks {
					delete(record, "backlinks")
				}
				if err := l.rememberRead(kind, "handle:"+handle, record); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
