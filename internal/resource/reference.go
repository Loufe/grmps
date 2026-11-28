package resource

import (
	"context"
	"fmt"
	"maps"
	"slices"
)

func ApplyHandleListOperations(ctx context.Context, lookup *Lookup, kind Type, record Object, adds, removes []string) error {
	type edit struct{ add, remove []string }
	edits := map[string]*edit{}
	for operation, assignments := range [][]string{adds, removes} {
		for _, assignment := range assignments {
			op, err := ParseHandleListOperation(kind, assignment)
			if err != nil {
				return err
			}
			target, err := lookup.Find(ctx, op.Target, op.Ref)
			if err != nil {
				return err
			}
			item := edits[op.Path]
			if item == nil {
				item = &edit{}
				edits[op.Path] = item
			}
			if operation == 0 {
				item.add = append(item.add, target.Str("handle"))
			} else {
				item.remove = append(item.remove, target.Str("handle"))
			}
		}
	}

	for _, path := range slices.Sorted(maps.Keys(edits)) {
		item := edits[path]
		if err := EditHandleList(record, path, item.add, item.remove); err != nil {
			return err
		}
	}
	return nil
}

func ApplyLinkOperations(ctx context.Context, lookup *Lookup, record Object, operations []LinkOperation) error {
	// Resolution produces native handles. Keep the caller's ID/handle intent
	// intact so reusing an operation cannot reinterpret an already resolved link.
	resolved := slices.Clone(operations)
	for i := range resolved {
		var err error
		resolved[i].Match, err = Clone(operations[i].Match)
		if err != nil {
			return err
		}
		resolved[i].Value, err = Clone(operations[i].Value)
		if err != nil {
			return err
		}
	}
	operations = resolved
	for _, op := range operations {
		for _, object := range []Object{op.Match, op.Value} {
			if err := ResolveReferences(ctx, lookup, object, op.Target); err != nil {
				return err
			}
		}
	}
	for _, op := range operations {
		if err := EditLink(record, op); err != nil {
			return err
		}
	}
	return nil
}

func ResolveReferences(ctx context.Context, lookup *Lookup, after Object, refType Type) error {
	grouped := map[Type][]string{}
	if err := VisitReferences(after, refType, func(kind Type, ref string) error {
		grouped[kind] = append(grouped[kind], ref)
		return nil
	}); err != nil {
		return err
	}
	for _, kind := range slices.SortedFunc(maps.Keys(grouped), Type.Compare) {
		if err := lookup.Resolve(ctx, kind, grouped[kind]); err != nil {
			return err
		}
	}
	return referenceWalk{
		strict: true,
		list: func(object Object, field string, target Type, refs []string) error {
			handles, err := lookup.Handles(ctx, target, refs)
			if err != nil {
				return err
			}
			object[field] = StringArray(handles)
			return nil
		},
		scalar: func(object Object, field string, target Type, ref string) error {
			record, err := lookup.Find(ctx, target, ref)
			if err != nil {
				return err
			}
			object[field] = record["handle"]
			return nil
		},
	}.walk(after, refType)
}

// VisitReferences reads only record-reference fields. Literal text beginning
// with $ is never interpreted as an operation dependency.
func VisitReferences(object Object, refType Type, visit func(Type, string) error) error {
	return referenceWalk{
		list: func(_ Object, _ string, target Type, refs []string) error {
			for _, ref := range refs {
				if err := visit(target, ref); err != nil {
					return err
				}
			}
			return nil
		},
		scalar: func(_ Object, _ string, target Type, ref string) error { return visit(target, ref) },
	}.walk(object, refType)
}

// referenceWalk visits the editable record-reference fields of an object in
// sorted field order: each handle list once with its entries, and each
// nonempty scalar reference. A strict walk, which resolves edit input, rejects
// malformed references; a lenient walk, which collects them, skips them.
type referenceWalk struct {
	strict bool
	list   func(object Object, field string, target Type, refs []string) error
	scalar func(object Object, field string, target Type, ref string) error
}

func (w referenceWalk) walk(object Object, refType Type) error {
	for _, field := range slices.Sorted(maps.Keys(object)) {
		value := object[field]
		if target, ok := HandleListTarget(field); ok {
			refs, err := w.handleList(field, value)
			if err != nil {
				return err
			}
			if err := w.list(object, field, target, refs); err != nil {
				return err
			}
			continue
		}
		collection := editableScalarReferences[field]
		if field == "ref" {
			collection = refType
		}
		if collection != (Type{}) {
			ref, ok := value.(string)
			if w.strict && (!ok || field == "ref" && ref == "") {
				return fmt.Errorf("%s needs a target ID or handle", field)
			}
			if ref != "" {
				if err := w.scalar(object, field, collection, ref); err != nil {
					return err
				}
			}
			continue
		}
		if err := w.nested(field, value); err != nil {
			return err
		}
	}
	return nil
}

// handleList returns a list's references; a lenient walk keeps only strings.
func (w referenceWalk) handleList(field string, value any) ([]string, error) {
	items, ok := value.([]any)
	if !ok && w.strict {
		return nil, fmt.Errorf("%s must be a handle list", field)
	}
	refs := make([]string, 0, len(items))
	for i, item := range items {
		ref, ok := item.(string)
		if w.strict && (!ok || ref == "") {
			return nil, fmt.Errorf("%s[%d] needs an ID or handle", field, i)
		}
		if ok {
			refs = append(refs, ref)
		}
	}
	return refs, nil
}

// nested walks objects inside other fields; link list entries refer to the
// list's record type.
func (w referenceWalk) nested(field string, value any) error {
	switch value := value.(type) {
	case map[string]any:
		return w.walk(value, Type{})
	case []any:
		target, linked := LinkListTarget(field)
		for i, item := range value {
			child, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if w.strict && linked && Object(child).Str("ref") == "" {
				return fmt.Errorf("%s[%d].ref needs a target ID or handle", field, i)
			}
			if err := w.walk(child, target); err != nil {
				return err
			}
		}
	}
	return nil
}
