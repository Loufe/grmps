package planmodel

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

// ReconciliationBody is the part of a saved plan fixed at preparation: its tree
// binding and import provenance, including the source baseline. Apply never
// changes it, so checkpoints reuse its encoding.
type ReconciliationBody struct {
	Server     string            `json:"server"`
	Tree       string            `json:"tree"`
	Provenance *ImportProvenance `json:"provenance,omitempty"`
}

// ReconciliationProgress is the working state apply rewrites after each step:
// planned records rebased by native effects, guards, verified readbacks,
// upload and merge state, recovery state and the effective limits.
type ReconciliationProgress struct {
	Limits             PlanLimits                 `json:"limits"`
	Steps              []SavedStep                `json:"steps"`
	Completed          int                        `json:"completed"`
	Results            map[string]ResultReference `json:"results"`
	Guards             []resource.RecordSnapshot  `json:"guards"`
	Families           []SavedFamily              `json:"families,omitempty"`
	FamiliesCompleted  int                        `json:"families_completed"`
	Uploads            []SavedUpload              `json:"uploads,omitempty"`
	Merges             []SavedMerge               `json:"merges,omitempty"`
	MergesCompleted    int                        `json:"merges_completed"`
	NativeEffects      []RecordEffect             `json:"native_effects,omitempty"`
	NativeDiffComplete *bool                      `json:"native_diff_complete,omitempty"`
	Pending            *PendingWrite              `json:"pending,omitempty"`
}

// ImportIdentities returns the import provenance mappings with each media
// placeholder replaced by the handle its verified upload bound in progress, so
// the body keeps the identities exactly as prepared.
func (plan Reconciliation) ImportIdentities() []ImportIdentity {
	if plan.Provenance == nil {
		return nil
	}
	bound := map[string]string{}
	for _, upload := range plan.Uploads {
		if upload.Verified {
			bound[upload.Placeholder] = upload.Handle
		}
	}
	identities := slices.Clone(plan.Provenance.Mappings)
	for i, identity := range identities {
		if handle, found := bound[identity.Handle]; found && identity.Kind == "media" {
			identities[i].Handle = handle
		}
	}
	return identities
}

type savedReconciliation struct {
	Version  int                    `json:"version"`
	Body     json.RawMessage        `json:"body"`
	Progress ReconciliationProgress `json:"progress"`
}

// EncodeBody encodes a plan body once for reuse by EncodeSaved.
func EncodeBody(body ReconciliationBody) ([]byte, error) {
	data, err := resource.Encode(body)
	return bytes.TrimSuffix(data, []byte("\n")), err
}

// EncodeSaved encodes a saved plan from its already encoded body and progress.
func EncodeSaved(body []byte, progress ReconciliationProgress) ([]byte, error) {
	return resource.Encode(savedReconciliation{Version: ReconciliationVersion, Body: body, Progress: progress})
}

func (plan Reconciliation) MarshalJSON() ([]byte, error) {
	body, err := EncodeBody(plan.ReconciliationBody)
	if err != nil {
		return nil, err
	}
	data, err := EncodeSaved(body, plan.ReconciliationProgress)
	return bytes.TrimSuffix(data, []byte("\n")), err
}

// UnmarshalJSON decodes the body and progress strictly. The version is read
// first, so a plan of another version reports the unsupported format rather
// than its first unknown field.
func (plan *Reconciliation) UnmarshalJSON(data []byte) error {
	var version struct {
		Version int `json:"version"`
	}
	if err := jsoninput.Decode(data, &version); err != nil {
		return err
	}
	if version.Version != ReconciliationVersion {
		return fmt.Errorf("unsupported reconciliation plan version %d (expected %d); regenerate unexecuted plans with current prepare commands; preserve execution/recovery state and inspect any committed records before replacing a previously executed plan", version.Version, ReconciliationVersion)
	}
	var saved savedReconciliation
	if err := jsoninput.DecodeStrict(data, &saved); err != nil {
		return err
	}
	var body ReconciliationBody
	if err := jsoninput.DecodeStrict(saved.Body, &body); err != nil {
		return err
	}
	*plan = Reconciliation{ReconciliationBody: body, ReconciliationProgress: saved.Progress}
	return nil
}
