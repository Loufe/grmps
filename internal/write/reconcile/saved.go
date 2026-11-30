package reconcile

import (
	"cmp"
	"context"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"time"

	"github.com/Loufe/grmps/internal/atomicfile"
	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/importplan"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/observe"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
)

// maxSavedPlanBytes is the largest plan Load reads, so no larger plan or
// checkpoint is ever published.
const maxSavedPlanBytes = fileinput.MaxBufferedInputBytes

// Create publishes a new private plan, refusing to replace an existing file.
func Create(path string, plan planmodel.Reconciliation) error {
	data, err := encodeReconciliationPlan(plan, planFiles{})
	if err != nil {
		return err
	}
	return atomicfile.Create(path, atomicfile.Bytes(data))
}

// saveReconciliationPlan replaces a private plan atomically, reusing the
// encoded immutable body. A failed save can be recovered by checking the
// planned handle/state.
func saveReconciliationPlan(ctx context.Context, path string, plan planmodel.Reconciliation, files planFiles) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	path, err := canonicalReconciliationPath(path)
	if err != nil {
		return err
	}
	data, err := encodeReconciliationPlan(plan, files)
	if err != nil {
		return err
	}
	return files.write(path, data)
}

// encodeReconciliationPlan keeps every published plan within the size Load
// accepts. Progress grows as records are stored, so a checkpoint can cross the
// limit mid-apply; refusing it leaves the last readable checkpoint in place.
func encodeReconciliationPlan(plan planmodel.Reconciliation, files planFiles) ([]byte, error) {
	body, err := files.encodeBody(plan)
	if err != nil {
		return nil, err
	}
	data, err := planmodel.EncodeSaved(body, plan.ReconciliationProgress)
	if err != nil {
		return nil, err
	}
	limit := cmp.Or(files.limit, maxSavedPlanBytes)
	if len(data) > limit {
		return nil, fmt.Errorf("reconciliation plan requires %d bytes (limit %d), so it was not saved and any saved copy keeps its last readable checkpoint: %w", len(data), limit, fileinput.ErrTooLarge)
	}
	return data, nil
}

func saveReconciliation(ctx context.Context, path string, plan planmodel.Reconciliation, files planFiles) error {
	defer observe.StartPhase(ctx, "progress_save")()
	return saveReconciliationPlan(ctx, path, plan, files)
}

// Checkpoints preserve known effects after dispatch or recovery even when the
// command is canceled. The caller retains its write lock throughout this bounded
// cleanup; new mutations continue to use the original command context.
func checkpointReconciliation(ctx context.Context, path string, plan planmodel.Reconciliation, files planFiles) error {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	return saveReconciliation(cleanup, path, plan, files)
}

func Load(ctx context.Context, path string) (planmodel.Reconciliation, error) {
	data, err := fileinput.Read(ctx, path, maxSavedPlanBytes)
	if err != nil {
		return planmodel.Reconciliation{}, err
	}
	var plan planmodel.Reconciliation
	if err = jsoninput.DecodeStrict(data, &plan); err != nil {
		return plan, err
	}
	return plan, validateSavedReconciliation(plan)
}

// validateSavedReconciliation keeps decoding separate from recovery invariants.
func validateSavedReconciliation(plan planmodel.Reconciliation) error {
	if err := validateSavedProvenance(plan); err != nil {
		return err
	}
	if err := validateSavedProgress(plan); err != nil {
		return err
	}
	if err := validateSavedNativeEffects(plan); err != nil {
		return err
	}
	if err := validateSavedFamilies(plan); err != nil {
		return err
	}
	if err := validateSavedUploads(plan); err != nil {
		return err
	}
	if err := validateSavedResults(plan); err != nil {
		return err
	}
	return validateSavedRecordIdentities(plan)
}

func validateSavedProvenance(plan planmodel.Reconciliation) error {
	if p := plan.Provenance; p != nil {
		if p.Baseline == nil {
			return fmt.Errorf("import plan has no source baseline; recreate pending imports with current import match/prepare")
		}
		baselineHash, err := importplan.BundleHash(*p.Baseline)
		if err != nil {
			return err
		}
		if p.BaselineSHA256 != baselineHash || p.SHA256 != p.Baseline.Origin.SHA256 || p.Format != p.Baseline.Origin.Format {
			return fmt.Errorf("import source baseline does not match its saved checksum/format; recreate the pending plan from the reviewed bundle and mapping")
		}
		if _, err := p.Baseline.Snapshot(); err != nil {
			return fmt.Errorf("invalid import source baseline: %w", err)
		}
		for _, mapping := range p.Mappings {
			if !mapping.Kind.Valid() {
				return fmt.Errorf("import identity %s has invalid kind %q", mapping.Source, mapping.Kind)
			}
		}
	}
	return nil
}

func validateSavedProgress(plan planmodel.Reconciliation) error {
	if plan.Completed < 0 || plan.Completed > len(plan.Steps) || plan.Server == "" || plan.Tree == "" || plan.Results == nil || plan.Guards == nil {
		return fmt.Errorf("invalid reconciliation plan")
	}
	for _, step := range plan.Steps {
		if planmodel.ChangesEventPrimaries(step) != (step.RecordChanges > 0) || step.RecordChanges < 0 {
			return fmt.Errorf("invalid event record-change bound")
		}
	}
	if err := plan.Limits.Check(plan); err != nil {
		return err
	}
	if plan.FamiliesCompleted < 0 || plan.FamiliesCompleted > len(plan.Families) {
		return fmt.Errorf("invalid family progress")
	}
	if err := validateSavedMerges(plan); err != nil {
		return err
	}
	return nil
}

func validateSavedNativeEffects(plan planmodel.Reconciliation) error {
	if plan.Pending != nil {
		if _, err := pendingTargetState(plan, plan.Pending.Target); err != nil {
			return err
		}
	}
	for _, effect := range plan.NativeEffects {
		if err := validateSavedEffect(effect); err != nil {
			return err
		}
	}
	return nil
}

func validateSavedFamilies(plan planmodel.Reconciliation) error {
	families := map[string]bool{}
	for _, family := range plan.Families {
		if family.After.Str("handle") == "" || family.Before.Str("handle") != family.After.Str("handle") {
			return fmt.Errorf("invalid planned family")
		}
		if families[family.After.Str("handle")] {
			return fmt.Errorf("duplicate planned family %s", family.After.Str("handle"))
		}
		families[family.After.Str("handle")] = true
		if err := resource.ValidateFamilyParents(family.After); err != nil {
			return err
		}
		for _, person := range family.People {
			if person.Handle == "" || (person.List != "family_list" && person.List != "parent_family_list") {
				return fmt.Errorf("invalid family participant")
			}
		}
	}
	return nil
}

func validateSavedUploads(plan planmodel.Reconciliation) error {
	uploads := map[string]bool{}
	boundUploads := map[string]string{}
	for _, upload := range plan.Uploads {
		_, hashErr := hex.DecodeString(upload.SHA256)
		if upload.Placeholder == "" || !filepath.IsAbs(upload.File) || len(upload.SHA256) != 64 || hashErr != nil || upload.Bytes <= 0 || upload.MIME == "" {
			return fmt.Errorf("invalid saved upload")
		}
		if upload.Handle != "" && !upload.Sent || upload.Verified && (upload.Handle == "" || upload.Original == nil) || upload.Original != nil && upload.Original.Str("handle") != upload.Handle {
			return fmt.Errorf("invalid saved upload progress")
		}
		if upload.Handle != "" {
			if other, exists := boundUploads[upload.Handle]; exists {
				return fmt.Errorf("media handle %s is bound to both %s and %s", upload.Handle, other, upload.Placeholder)
			}
			boundUploads[upload.Handle] = upload.Placeholder
		}
		if uploads[upload.Placeholder] {
			return fmt.Errorf("duplicate saved upload %s", upload.Placeholder)
		}
		uploads[upload.Placeholder] = true
	}
	return nil
}

func validateSavedResults(plan planmodel.Reconciliation) error {
	for key, result := range plan.Results {
		if kind, ok := resource.Find(result.Type); !ok || kind.Singular != result.Type || key == "" || result.Handle == "" {
			return fmt.Errorf("invalid result mapping %q", key)
		}
	}
	return nil
}

func validateSavedRecordIdentities(plan planmodel.Reconciliation) error {
	seen := map[string]bool{}
	for _, step := range plan.Steps {
		kind := step.Type
		if kind == (resource.Type{}) || step.After.Str("handle") == "" {
			return fmt.Errorf("invalid planned type/handle")
		}
		key := kind.Name + "/" + step.After.Str("handle")
		if seen[key] {
			return fmt.Errorf("duplicate planned record %s", key)
		}
		seen[key] = true
		if step.Before != nil && step.Before.Str("handle") != step.After.Str("handle") {
			return fmt.Errorf("planned update changes a handle")
		}
	}
	for _, guard := range plan.Guards {
		kind := guard.Type
		if kind == (resource.Type{}) || guard.Record.Str("handle") == "" {
			return fmt.Errorf("invalid guarded type/handle")
		}
		key := kind.Name + "/" + guard.Record.Str("handle")
		if seen[key] {
			return fmt.Errorf("duplicate planned/guarded record %s", key)
		}
		seen[key] = true
	}
	return nil
}
