package write

import (
	"context"
	"errors"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
)

// MapEditOptions edits media bounds or place coordinates. Place coordinates
// may also cite a citation and append a reference URL when absent.
type MapEditOptions struct {
	Kind                                       resource.Type
	Ref, Expect, Latitude, Longitude, Citation string
	URL                                        resource.Object
	Bounds                                     []any
	Index                                      int
	Clear, DryRun                              bool
}

func prepareMapEdit(ctx context.Context, client *gramps.Client, opts MapEditOptions) (MutationPlan, string, error) {
	kind := opts.Kind
	if kind != resource.Media && kind != resource.Places {
		return MutationPlan{}, "", errors.New("invalid map record kind")
	}
	plan, err := PlanPrepared(ctx, resource.NewLookup(client), MutationInput{Kind: kind, Ref: opts.Ref}, func(ctx context.Context, lookup *resource.Lookup, record resource.Object) (resource.Object, error) {
		if kind == resource.Media {
			return record, resource.EditMapBounds(record, opts.Bounds, opts.Index, opts.Clear)
		}
		if opts.Clear {
			record["lat"], record["long"] = "", ""
		} else {
			lat, err := collection.DecimalCoordinate(opts.Latitude, true)
			if err != nil {
				return nil, err
			}
			lon, err := collection.DecimalCoordinate(opts.Longitude, false)
			if err != nil {
				return nil, err
			}
			record["lat"], record["long"] = lat, lon
		}
		if opts.URL != nil {
			validated, err := resource.MutationPatch(kind, resource.Object{"urls": []any{map[string]any(opts.URL)}}, nil, nil)
			if err != nil {
				return nil, err
			}
			if err := resource.AppendURL(record, resource.List(validated["urls"])[0]); err != nil {
				return nil, err
			}
		}
		if opts.Citation != "" {
			handles, err := lookup.Handles(ctx, resource.Citations, []string{opts.Citation})
			if err != nil {
				return nil, err
			}
			if err := resource.EditHandleList(record, "citation_list", handles, nil); err != nil {
				return nil, err
			}
		}
		return record, nil
	})
	if err != nil {
		return plan, "", err
	}
	hash, err := MutationReviewHash(ctx, client, plan)
	return plan, hash, err
}

func (runtime Runtime) EditMap(ctx context.Context, opts MapEditOptions) (MutationResult, error) {
	return runtime.ApplyReviewedMutation(ctx, Review{Expect: opts.Expect, DryRun: opts.DryRun}, "map record or tree changed since review; no write sent", func(ctx context.Context, client *gramps.Client) (MutationPlan, string, error) {
		return prepareMapEdit(ctx, client, opts)
	})
}
