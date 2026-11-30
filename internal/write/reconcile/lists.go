package reconcile

import (
	"context"
	"slices"

	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
)

func planSavedLists(ctx context.Context, lookup *resource.Lookup, op planmodel.Operation) (write.MutationPlan, error) {
	kind, _ := resource.Find(op.Type)
	return write.PlanPrepared(ctx, lookup, write.MutationInput{Kind: kind, Ref: op.Ref}, func(ctx context.Context, _ *resource.Lookup, base resource.Object) (resource.Object, error) {
		patch, err := resource.MutationPatch(kind, op.Input, nil, nil)
		if err != nil {
			return nil, err
		}
		if err := resource.ResolveReferences(ctx, lookup, patch, resource.Type{}); err != nil {
			return nil, err
		}
		base, err = resource.ApplyPatch(kind, base, patch)
		if err != nil {
			return nil, err
		}
		names := slices.Clone(op.Names)
		slices.SortStableFunc(names, func(a, b planmodel.NameInput) int {
			if a.Primary && !b.Primary {
				return -1
			}
			if b.Primary && !a.Primary {
				return 1
			}
			return 0
		})
		for _, name := range names {
			validated, err := resource.MutationPatch(kind, resource.Object{"primary_name": name.Input}, nil, nil)
			if err != nil {
				return nil, err
			}
			input := validated.Obj("primary_name")
			if err := resource.ResolveReferences(ctx, lookup, input, resource.Type{}); err != nil {
				return nil, err
			}
			if _, err := resource.AppendName(base, input); err != nil {
				return nil, err
			}
		}
		for _, input := range op.URLs {
			validated, err := resource.MutationPatch(kind, resource.Object{"urls": []any{input}}, nil, nil)
			if err != nil {
				return nil, err
			}
			if err := resource.AppendURL(base, resource.List(validated["urls"])[0]); err != nil {
				return nil, err
			}
		}
		for _, ref := range listRefs(op) {
			link, err := resource.NewLinkOperation(kind, "add", ref.list, ref.input)
			if err != nil {
				return nil, err
			}
			if err := resource.ApplyLinkOperations(ctx, lookup, base, []resource.LinkOperation{link}); err != nil {
				return nil, err
			}
		}
		return base, nil
	})
}

type listRef struct {
	list  string
	input resource.Object
}

// listRefs are the native references an operation appends to its record.
func listRefs(op planmodel.Operation) []listRef {
	refs := []listRef{}
	for _, input := range op.RepositoryRefs {
		refs = append(refs, listRef{"reporef_list", input})
	}
	for _, input := range op.PersonRefs {
		refs = append(refs, listRef{"person_ref_list", input})
	}
	return refs
}
