package reconcile

import (
	"container/heap"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
)

var operationKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*$`)

// dependencyOrder preserves input order among ready operations, always taking
// the smallest ready index next, and rejects cycles instead of guessing how to
// split an unsafe set of writes.
func dependencyOrder(labels []string, dependencies [][]int) ([]int, error) {
	waiting := make([]int, len(labels))
	dependents := make([][]int, len(labels))
	ready := &readyIndices{}
	for i, deps := range dependencies {
		waiting[i] = len(deps)
		for _, dep := range deps {
			dependents[dep] = append(dependents[dep], i)
		}
		if len(deps) == 0 {
			heap.Push(ready, i)
		}
	}
	order := make([]int, 0, len(labels))
	for ready.Len() > 0 {
		next := heap.Pop(ready).(int)
		order = append(order, next)
		for _, dependent := range dependents[next] {
			if waiting[dependent]--; waiting[dependent] == 0 {
				heap.Push(ready, dependent)
			}
		}
	}
	if len(order) < len(labels) {
		blocked := []string{}
		for i, label := range labels {
			if waiting[i] > 0 {
				blocked = append(blocked, label)
			}
		}
		return nil, fmt.Errorf("dependency cycle involving %s", strings.Join(blocked, ", "))
	}
	return order, nil
}

// readyIndices is a min-heap of operation indices whose dependencies are done.
type readyIndices []int

func (h readyIndices) Len() int           { return len(h) }
func (h readyIndices) Less(i, j int) bool { return h[i] < h[j] }
func (h readyIndices) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *readyIndices) Push(x any)        { *h = append(*h, x.(int)) }
func (h *readyIndices) Pop() any {
	last := (*h)[len(*h)-1]
	*h = (*h)[:len(*h)-1]
	return last
}

type orderedOperation struct {
	index       int
	mutation    write.PreparedMutation
	lists       savedLists
	uploadPatch resource.Object
}

func orderReconciliationOperations(operations []planmodel.Operation) ([]orderedOperation, error) {
	if len(operations) == 0 {
		return nil, fmt.Errorf("operations are empty")
	}
	keys := map[string]int{}
	kinds := make([]resource.Type, len(operations))
	labels := make([]string, len(operations))
	prepared := make([]orderedOperation, len(operations))
	for i, op := range operations {
		kind, ok := resource.Find(op.Type)
		if !ok {
			return nil, fmt.Errorf("operation %d has unknown type %s", i+1, op.Type)
		}
		kinds[i] = kind
		if err := prepared[i].prepareOperation(i, op, kind); err != nil {
			return nil, err
		}
		labels[i] = fmt.Sprintf("operation %d", i+1)
		if op.Key != "" {
			if !operationKey.MatchString(op.Key) {
				return nil, fmt.Errorf("invalid operation key %q; use letters, digits, underscore or hyphen, starting with a letter or underscore", op.Key)
			}
			if _, exists := keys[op.Key]; exists {
				return nil, fmt.Errorf("duplicate operation key %s", op.Key)
			}
			keys[op.Key] = i
			labels[i] += " ($" + op.Key + ")"
		}
		prepared[i].index = i
		if op.Upload != nil {
			// Uploads have a metadata patch but no generic record creation.
			patch, err := resource.MutationPatch(kind, op.Input, nil, nil)
			if err != nil {
				return nil, fmt.Errorf("operation %d: %w", i+1, err)
			}
			prepared[i].uploadPatch = patch
		} else if op.Task == nil && op.Merge == nil {
			mutation, err := (write.MutationInput{Kind: kind, Ref: op.Ref, Input: op.Input}).PrepareRecord()
			if err != nil {
				return nil, fmt.Errorf("operation %d: %w", i+1, err)
			}
			prepared[i].mutation = mutation
		}
	}
	dependencies := make([][]int, len(operations))
	previous := map[string]int{}
	for i, op := range operations {
		var err error
		dependencies[i], err = prepared[i].dependencies(op, kinds, keys)
		if err != nil {
			return nil, err
		}
		if op.Ref != "" {
			target := kinds[i].Name + "/" + op.Ref
			if prev, exists := previous[target]; exists {
				dependencies[i] = append(dependencies[i], prev)
			}
			previous[target] = i
		}
	}
	order, err := dependencyOrder(labels, dependencies)
	if err != nil {
		return nil, err
	}
	result := make([]orderedOperation, 0, len(order))
	for _, i := range order {
		result = append(result, prepared[i])
	}
	return result, nil
}

// dependencies checks and collects references to keyed operations.
func (o orderedOperation) dependencies(op planmodel.Operation, kinds []resource.Type, keys map[string]int) ([]int, error) {
	i := o.index
	var dependencies []int
	add := func(kind resource.Type, ref string) error {
		key, alias := strings.CutPrefix(ref, "$")
		if !alias {
			return nil
		}
		dep, exists := keys[key]
		if !exists {
			return fmt.Errorf("operation %d references unknown key %s", i+1, ref)
		}
		if kinds[dep].Name != kind.Name {
			return fmt.Errorf("operation %d expects a %s for %s, which names a %s", i+1, kind.Singular, ref, kinds[dep].Singular)
		}
		dependencies = append(dependencies, dep)
		return nil
	}
	if err := add(kinds[i], op.Ref); err != nil {
		return nil, err
	}
	if err := visitTaskDependencies(op.Task, add); err != nil {
		return nil, err
	}
	for _, name := range op.Names {
		if err := resource.VisitReferences(name.Input, resource.Type{}, add); err != nil {
			return nil, err
		}
	}
	for _, link := range o.lists.links {
		if err := resource.VisitReferences(link.Value, link.Target, add); err != nil {
			return nil, err
		}
	}
	if o.uploadPatch != nil {
		if err := resource.VisitReferences(o.uploadPatch, resource.Type{}, add); err != nil {
			return nil, err
		}
	} else if err := o.mutation.VisitPatchReferences(add); err != nil {
		return nil, err
	}
	for _, subject := range op.To {
		kind, ref, _ := operationSubject(kinds[i], subject)
		if err := add(kind, ref); err != nil {
			return nil, err
		}
	}
	for _, link := range op.EventLinks {
		kind, ref, _ := operationSubject(kinds[i], link.To)
		if err := add(kind, ref); err != nil {
			return nil, err
		}
		if err := resource.VisitReferences(link.Input, resource.Type{}, add); err != nil {
			return nil, err
		}
	}
	if op.Transfer != nil {
		for _, subject := range []string{op.Transfer.From, op.Transfer.To} {
			kind, ref, _ := operationSubject(kinds[i], subject)
			if err := add(kind, ref); err != nil {
				return nil, err
			}
		}
	}
	if op.Merge != nil {
		for _, ref := range []string{op.Merge.Survivor, op.Merge.Other} {
			if err := add(kinds[i], ref); err != nil {
				return nil, err
			}
		}
	}
	for _, link := range op.MediaLinks {
		if err := resource.VisitReferences(link.Input, resource.Type{}, add); err != nil {
			return nil, err
		}
		kind, ref, _, err := resource.ParseSubject(link.To)
		if err != nil {
			return nil, err
		}
		if err := add(kind, ref); err != nil {
			return nil, err
		}
	}
	if op.Family != nil {
		if err := validateFamilyMembers(*op.Family, kinds, keys); err != nil {
			return nil, err
		}
	}
	return dependencies, nil
}

func visitTaskDependencies(task *planmodel.TaskInput, visit func(resource.Type, string) error) error {
	if task == nil {
		return nil
	}
	if task.Subjects != nil {
		for _, subject := range *task.Subjects {
			target, ref, err := resource.ParseTarget(subject)
			if err != nil {
				return err
			}
			if err := visit(target, ref); err != nil {
				return err
			}
		}
	}
	return visit(resource.Notes, task.DescriptionNote)
}

func combinePlannedStep(previous *planmodel.SavedStep, next write.Step) error {
	for _, old := range resource.ComponentChanges(previous.Before, previous.After) {
		for _, changed := range resource.ComponentChanges(next.Before, next.After) {
			a, b := old.Str("field"), changed.Str("field")
			if a == b || strings.HasPrefix(a, b+".") || strings.HasPrefix(b, a+".") {
				if a == b && preservesItems(old, previous.After) && preservesItems(changed, next.After) {
					continue
				}
				return fmt.Errorf("incompatible planned changes to %s/%s field %s", previous.Type, previous.After.Str("handle"), previous.Type.Kind().FieldLabel(b))
			}
		}
	}
	previous.After = next.After
	return nil
}

// Successive insertions preserve each occurrence and its metadata in order.
// SelectPrimaryEventReference can also move a selected vital event forward.
func preservesItems(change, after resource.Object) bool {
	list, ok := change["to"].([]any)
	if !ok {
		return false
	}
	required, _ := change["from"].([]any)
	events := change.Str("field") == "event_ref_list"
	for i, item := range list {
		if len(required) == 0 {
			return true
		}
		if reflect.DeepEqual(item, required[0]) {
			required = required[1:]
		} else if events && resource.PrimaryEventAt(after, i) != "" {
			if j := slices.IndexFunc(required, func(old any) bool { return reflect.DeepEqual(old, item) }); j >= 0 {
				required = slices.Concat(required[:j], required[j+1:])
			}
		}
	}
	return len(required) == 0
}

// Final snapshots can acquire dependencies when later patches are combined
// into an earlier create. Order the actual writes after combination too.
func orderReconciliationSteps(steps []planmodel.SavedStep) ([]planmodel.SavedStep, error) {
	creates := map[string]int{}
	events := map[string]int{}
	labels := make([]string, len(steps))
	dependencies := make([][]int, len(steps))
	for i, step := range steps {
		labels[i] = step.Type.Name + "/" + step.After.Str("handle")
		if step.Before == nil {
			creates[labels[i]] = i
		}
		if step.Type == resource.Events {
			events[labels[i]] = i
		}
	}
	for i, step := range steps {
		// Gramps accepts a person reference to a person created later in the
		// plan. Ordering by it would make mutual associations a cycle.
		references := maps.Clone(step.After)
		delete(references, "person_ref_list")
		if err := resource.VisitReferences(references, resource.Type{}, func(kind resource.Type, ref string) error {
			key := kind.Name + "/" + ref
			dep, exists := creates[key]
			// Primary selections validate the event's planned type. Store
			// changed events before subjects that select or reference them.
			if kind == resource.Events {
				dep, exists = events[key]
			}
			if exists {
				dependencies[i] = append(dependencies[i], dep)
			}
			return nil
		}); err != nil {
			return nil, err
		}
	}
	order, err := dependencyOrder(labels, dependencies)
	if err != nil {
		return nil, fmt.Errorf("combined writes: %w", err)
	}
	result := make([]planmodel.SavedStep, 0, len(steps))
	for _, index := range order {
		result = append(result, steps[index])
	}
	return result, nil
}
