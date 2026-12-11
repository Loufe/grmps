package reconcile

import (
	"context"
	"fmt"
	"strings"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/media"
	"github.com/Loufe/grmps/internal/write/merge"
)

// PrepareOperations validates the operations and orders their record patches
// without contacting the server. The returned function borrows the operations
// until planning finishes. Keep them unchanged for that call.
func PrepareOperations(operations []planmodel.Operation) (func(context.Context, *gramps.Client) (planmodel.Reconciliation, error), error) {
	order, err := orderReconciliationOperations(operations)
	if err != nil {
		return nil, err
	}
	for i, op := range operations {
		if op.Task != nil {
			if err := op.Task.Validate(); err != nil {
				return nil, fmt.Errorf("operation %d: %w", i+1, err)
			}
		}
		if op.Upload != nil {
			if err := (media.UploadOptions{File: op.Upload.File, MIME: op.Upload.MIME, To: op.To}).Validate(); err != nil {
				return nil, fmt.Errorf("operation %d: %w", i+1, err)
			}
		}
	}
	return func(ctx context.Context, client *gramps.Client) (planmodel.Reconciliation, error) {
		return prepare(ctx, client, operations, order)
	}, nil
}

// validateOperation checks the supported field combinations before dependency resolution.
func validateOperation(i int, op planmodel.Operation, kind resource.Type) error {
	if err := validateTaskOperation(op, kind); err != nil {
		return err
	}
	if err := validateRecordAdditions(op, kind); err != nil {
		return err
	}
	if err := validateExclusiveOperations(i, op); err != nil {
		return err
	}
	if err := validateTransferOperation(i, op, kind); err != nil {
		return err
	}
	if err := validateMergeOperation(i, op, kind); err != nil {
		return err
	}
	return validateOperationAttachments(i, op, kind)
}

// Tasks and native transfers/merges exclude the same ordinary record fields.
// Ref and key remain separate because these workflows have different identity rules.
func hasRecordMutationFields(op planmodel.Operation) bool {
	return len(op.Input) > 0 || len(op.To) > 0 || op.Family != nil || op.Upload != nil || len(op.Names) > 0 || len(op.URLs) > 0 || len(op.MediaLinks) > 0 || len(op.EventLinks) > 0 || len(op.RepositoryRefs) > 0 || len(op.PersonRefs) > 0
}

func validateTaskOperation(op planmodel.Operation, kind resource.Type) error {
	if op.Task != nil && (kind != resource.Sources || hasRecordMutationFields(op)) {
		return fmt.Errorf("task requires type source and cannot combine generic mutation fields")
	}
	return nil
}

func validateRecordAdditions(op planmodel.Operation, kind resource.Type) error {
	if len(op.Names) > 0 && kind != resource.People {
		return fmt.Errorf("names require type person")
	}
	for _, name := range op.Names {
		if _, err := resource.MutationPatch(kind, resource.Object{"primary_name": name.Input}, nil, nil); err != nil {
			return err
		}
	}
	if len(op.URLs) > 0 {
		values := []any{}
		for _, u := range op.URLs {
			values = append(values, u)
		}
		if _, err := resource.MutationPatch(kind, resource.Object{"urls": values}, nil, nil); err != nil {
			return err
		}
	}
	if len(op.RepositoryRefs) > 0 && kind != resource.Sources {
		return fmt.Errorf("repository_refs requires type source")
	}
	if len(op.PersonRefs) > 0 && kind != resource.People {
		return fmt.Errorf("person_refs requires type person")
	}
	for _, ref := range listRefs(op) {
		if _, err := resource.NewLinkOperation(kind, "add", ref.list, ref.input); err != nil {
			return err
		}
	}
	if op.Family != nil && (kind != resource.Families || op.Ref == "" && op.Key == "") {
		return fmt.Errorf("family memberships require type family and ref or key")
	}
	if op.Upload != nil && (kind != resource.Media || op.Ref != "" || op.Upload.File == "") {
		return fmt.Errorf("upload requires type media, a file, and no existing ref")
	}
	if len(op.MediaLinks) > 0 && kind != resource.Media {
		return fmt.Errorf("media_links requires type media")
	}
	return nil
}

func validateExclusiveOperations(i int, op planmodel.Operation) error {
	if op.Transfer != nil || op.Merge != nil {
		if op.Transfer != nil && op.Merge != nil || hasRecordMutationFields(op) || op.Task != nil {
			return fmt.Errorf("operation %d: transfer and merge cannot combine with other operation fields", i+1)
		}
	}
	return nil
}

func validateTransferOperation(i int, op planmodel.Operation, kind resource.Type) error {
	if transfer := op.Transfer; transfer != nil {
		if kind != resource.Events || op.Ref == "" {
			return fmt.Errorf("operation %d: transfer requires type event and ref", i+1)
		}
		if err := (write.EventLinks{{To: transfer.From}, {To: transfer.To, Primary: transfer.Primary}}).Validate(); err != nil {
			return fmt.Errorf("operation %d: %w", i+1, err)
		}
	}
	return nil
}

func validateMergeOperation(i int, op planmodel.Operation, kind resource.Type) error {
	if input := op.Merge; input != nil && (merge.Lists[kind] == nil || op.Ref != "" || op.Key != "" || input.Survivor == "" || input.Other == "") {
		return fmt.Errorf("operation %d: merge requires a mergeable type, survivor and other, and no ref or key", i+1)
	}
	return nil
}

func validateOperationAttachments(i int, op planmodel.Operation, kind resource.Type) error {
	if len(op.EventLinks) > 0 {
		if kind != resource.Events {
			return fmt.Errorf("operation %d: event_links requires type event", i+1)
		}
		if err := write.EventLinks(op.EventLinks).Validate(); err != nil {
			return fmt.Errorf("operation %d: %w", i+1, err)
		}
	}
	if len(op.To) > 0 {
		if kind != resource.Citations && kind != resource.Notes && kind != resource.Media {
			return fmt.Errorf("operation %d: to is supported for citations, notes and media; events use event_links", i+1)
		}
		for _, subject := range op.To {
			if _, _, err := operationSubject(kind, subject); err != nil {
				return fmt.Errorf("operation %d: %w", i+1, err)
			}
		}
	}
	return nil
}

// validateFamilyMembers checks that keyed parents and children name person
// operations.
func validateFamilyMembers(family planmodel.FamilyInput, kinds []resource.Type, keys map[string]int) error {
	validate := func(ref string) error {
		if ref == "" {
			return nil
		}
		key, alias := strings.CutPrefix(ref, "$")
		if !alias {
			return nil
		}
		dep, exists := keys[key]
		if !exists || kinds[dep] != resource.People {
			return fmt.Errorf("family member %s must name a person operation", ref)
		}
		return nil
	}
	for _, ref := range []*string{family.Father, family.Mother} {
		if ref != nil {
			if err := validate(*ref); err != nil {
				return err
			}
		}
	}
	for _, child := range family.Children {
		if _, err := resource.ChildPatch(child); err != nil {
			return err
		}
		if err := validate(child.Str("ref")); err != nil {
			return err
		}
	}
	return nil
}

func operationSubject(kind resource.Type, subject string) (resource.Type, string, error) {
	if kind == resource.Media {
		target, ref, _, err := resource.ParseSubject(subject)
		return target, ref, err
	}
	if kind == resource.Events {
		name, ref, _ := strings.Cut(subject, ":")
		target, _ := resource.Find(name)
		return target, ref, nil // EventLinks.Validate checked the whole subject.
	}
	return resource.EvidenceSubject(kind, subject)
}
