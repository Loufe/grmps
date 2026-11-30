package resource

import (
	"context"
	"fmt"
	"maps"
	"net/url"
	"slices"

	"github.com/Loufe/grmps/internal/gramps"
)

type Reference struct {
	Type   Type
	Handle string
}

// BatchReferences warms native backlink handles in deterministic type batches.
// Callers retrieve these records with ByHandle, avoiding user ID resolution.
func (l *Lookup) BatchReferences(ctx context.Context, refs []Reference) error {
	groups := map[Type][]string{}
	for _, ref := range refs {
		groups[ref.Type] = append(groups[ref.Type], ref.Handle)
	}
	for _, kind := range slices.SortedFunc(maps.Keys(groups), Type.Compare) {
		if err := l.Batch(ctx, kind, groups[kind]); err != nil {
			return err
		}
	}
	return nil
}

// Incoming asks the server for authoritative backlinks, never inferring an
// empty list from an omitted response section.
func Incoming(ctx context.Context, client *gramps.Client, kind Type, handle string) ([]Reference, error) {
	record, err := ReadJSON[Object](ctx, client, kind.Name+"/"+url.PathEscape(handle), url.Values{"backlinks": {"true"}}, "expected a JSON record")
	if err != nil {
		return nil, err
	}
	return backlinkReferences(kind, record)
}

// backlinkReferences validates a native response without treating omitted or
// malformed metadata as an empty authoritative backlink set.
func backlinkReferences(kind Type, record Object) ([]Reference, error) {
	handle := record.Str("handle")
	links := record.Obj("backlinks")
	if links == nil {
		return nil, fmt.Errorf("server omitted backlinks for %s %s", kind.Singular, handle)
	}
	refs := []Reference{}
	for _, name := range slices.Sorted(maps.Keys(links)) {
		target, ok := Find(name)
		if !ok {
			return nil, fmt.Errorf("unknown backlink type %s", name)
		}
		handles, _, err := links.HandlesField(name)
		if err != nil {
			return nil, fmt.Errorf("%s backlinks: %w", kind.Singular, err)
		}
		seen := map[string]bool{}
		for _, value := range handles {
			if !seen[value] {
				refs = append(refs, Reference{target, value})
				seen[value] = true
			}
		}
	}
	return refs, nil
}

// Incoming reads authoritative backlinks without substituting planned overlays.
func (l *Lookup) Incoming(ctx context.Context, kind Type, handle string) ([]Reference, error) {
	return Incoming(ctx, l.client, kind, handle)
}
