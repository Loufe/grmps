package reconcile

import (
	"context"
	"fmt"
	"slices"

	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
)

type savedLists struct {
	names []planmodel.NameInput
	urls  []resource.Object
	links []resource.LinkOperation
}

func (lists *savedLists) prepare(op planmodel.Operation, kind resource.Type) error {
	if len(op.Names) > 0 && kind != resource.People {
		return fmt.Errorf("names require type person")
	}
	for _, name := range op.Names {
		patch, err := resource.MutationPatch(kind, resource.Object{"primary_name": name.Input}, nil, nil)
		if err != nil {
			return err
		}
		lists.names = append(lists.names, planmodel.NameInput{Primary: name.Primary, Input: patch.Obj("primary_name")})
	}
	slices.SortStableFunc(lists.names, func(a, b planmodel.NameInput) int {
		if a.Primary == b.Primary {
			return 0
		}
		if a.Primary {
			return -1
		}
		return 1
	})
	if len(op.URLs) > 0 {
		patch, err := resource.MutationPatch(kind, resource.Object{"urls": op.URLs}, nil, nil)
		if err != nil {
			return err
		}
		lists.urls, _, err = patch.ObjectsField("urls")
		if err != nil {
			return err
		}
	}
	if len(op.RepositoryRefs) > 0 && kind != resource.Sources {
		return fmt.Errorf("repository_refs requires type source")
	}
	if len(op.PersonRefs) > 0 && kind != resource.People {
		return fmt.Errorf("person_refs requires type person")
	}
	for _, group := range []struct {
		path   string
		inputs []resource.Object
	}{{"reporef_list", op.RepositoryRefs}, {"person_ref_list", op.PersonRefs}} {
		for _, input := range group.inputs {
			link, err := resource.NewLinkOperation(kind, "add", group.path, input)
			if err != nil {
				return err
			}
			lists.links = append(lists.links, link)
		}
	}
	return nil
}

func (o orderedOperation) planSavedLists(ctx context.Context, lookup *resource.Lookup, kind resource.Type, ref string) (write.MutationPlan, error) {
	return write.PlanPrepared(ctx, lookup, write.MutationInput{Kind: kind, Ref: ref}, func(ctx context.Context, lookup *resource.Lookup, base resource.Object) (resource.Object, error) {
		var err error
		if o.uploadPatch != nil {
			base, err = write.ApplyResolvedPatch(ctx, lookup, kind, base, o.uploadPatch)
		} else {
			base, err = o.mutation.ApplyRecordPatch(ctx, lookup, base)
		}
		if err != nil {
			return nil, err
		}
		for _, name := range o.lists.names {
			input, err := resource.Clone(name.Input)
			if err != nil {
				return nil, err
			}
			if err := resource.ResolveReferences(ctx, lookup, input, resource.Type{}); err != nil {
				return nil, err
			}
			if _, err := resource.AppendName(base, input); err != nil {
				return nil, err
			}
		}
		for _, url := range o.lists.urls {
			if err := resource.AppendURL(base, url); err != nil {
				return nil, err
			}
		}
		for i := range o.lists.links {
			if err := resource.ApplyLinkOperations(ctx, lookup, base, o.lists.links[i:i+1]); err != nil {
				return nil, err
			}
		}
		return base, nil
	})
}
