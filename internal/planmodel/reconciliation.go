package planmodel

import (
	"fmt"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/resource"
)

// SavedStep is one planned record write. RecordChanges bounds the records an
// event-type edit (ChangesEventPrimaries) may change, including the people the
// server recommits; it is zero for every other step.
type SavedStep struct {
	RecordChanges int             `json:"record_changes,omitempty"`
	Type          resource.Type   `json:"type"`
	Before        resource.Object `json:"before,omitempty"`
	After         resource.Object `json:"after"`
	Ref           string          `json:"ref,omitempty"`
	Stored        resource.Object `json:"stored,omitempty"`
}

// Reconciliation is a saved plan in memory. It is saved as an immutable body,
// fixed at preparation, and the progress rewritten after each step; see
// ReconciliationBody and ReconciliationProgress.
type Reconciliation struct {
	ReconciliationBody
	ReconciliationProgress
}

// ResultReference is the stable identity selected during preparation. IDs
// assigned by the server are filled in after verified execution.
type ResultReference struct {
	Type     string `json:"type"`
	Handle   string `json:"handle"`
	GrampsID string `json:"gramps_id,omitempty"`
}

const ReconciliationVersion = 12

// PendingPhase names the apply phase whose write a PendingTarget identifies.
type PendingPhase string

const (
	PendingRecords  PendingPhase = "records"
	PendingFamilies PendingPhase = "families"
)

// PendingTarget identifies the planned write whose response did not establish
// its outcome: step Index of Steps in the records phase, or of Families in the
// families phase. Its planned After state is the target's intended state.
type PendingTarget struct {
	Phase  PendingPhase  `json:"phase"`
	Index  int           `json:"index"`
	Type   resource.Type `json:"type"`
	Handle string        `json:"handle"`
}

// PendingWrite is an uncertain record or family write saved for recovery.
// Resume reads its target to decide whether it was stored instead of
// dispatching it again.
type PendingWrite struct {
	Target  PendingTarget `json:"target"`
	Outcome Outcome       `json:"outcome"`
}

type FamilyPerson struct {
	Handle  string `json:"handle"`
	List    string `json:"list"`
	Present bool   `json:"present"`
}
type SavedFamily struct {
	Before resource.Object `json:"before"`
	After  resource.Object `json:"after"`
	People []FamilyPerson  `json:"people"`
	Stored resource.Object `json:"stored,omitempty"`
}

// SavedMerge is a reviewed native merge. Merges run in plan order after every
// original, record and family write, each prepared again from live records.
// Survivor and Other are fixed handles, Accepted lists the reviewed discards
// and RecordChanges bounds the records the merge may change or remove. Pending holds the fresh review saved before dispatch, so resuming
// verifies a merge that may have committed against the incoming records it
// named instead of dispatching it again.
type SavedMerge struct {
	Type          resource.Type `json:"type"`
	Survivor      string        `json:"survivor"`
	SurvivorID    string        `json:"survivor_id"`
	Other         string        `json:"other"`
	OtherID       string        `json:"other_id"`
	Accepted      []string      `json:"accepted_discards"`
	RecordChanges int           `json:"record_changes"`
	Pending       *MergePlan    `json:"pending,omitempty"`
	Outcome       *Outcome      `json:"outcome,omitempty"`
	Diff          []RecordDiff  `json:"diff,omitempty"`
}

func (plan Reconciliation) MergesStarted() bool {
	return plan.MergesCompleted > 0 || len(plan.Merges) > 0 && plan.Merges[0].Pending != nil
}

// MergeSummary is the reviewed identity and saved state of one planned merge.
type MergeSummary struct {
	Merge            int        `json:"merge"`
	Type             string     `json:"type"`
	Survivor         string     `json:"survivor"`
	SurvivorHandle   string     `json:"survivor_handle"`
	Other            string     `json:"other"`
	OtherHandle      string     `json:"other_handle"`
	AcceptedDiscards []string   `json:"accepted_discards"`
	State            MergeState `json:"state"`
}

// MergeState is a planned merge's saved progress.
type MergeState string

const (
	MergePending    MergeState = "pending"
	MergeDispatched MergeState = "dispatched"
	MergeCompleted  MergeState = "completed"
)

func (plan Reconciliation) MergeSummary() []MergeSummary {
	summary := []MergeSummary{}
	for i, saved := range plan.Merges {
		state := MergePending
		if i < plan.MergesCompleted {
			state = MergeCompleted
		} else if saved.Pending != nil {
			state = MergeDispatched
		}
		summary = append(summary, MergeSummary{Merge: i + 1, Type: saved.Type.Singular, Survivor: saved.SurvivorID, SurvivorHandle: saved.Survivor, Other: saved.OtherID, OtherHandle: saved.Other, AcceptedDiscards: saved.Accepted, State: state})
	}
	return summary
}

type SavedUpload struct {
	Placeholder string          `json:"placeholder"`
	File        string          `json:"file"`
	SHA256      string          `json:"sha256"`
	Bytes       int64           `json:"bytes"`
	MIME        string          `json:"mime"`
	Sent        bool            `json:"sent"`
	Handle      string          `json:"handle,omitempty"`
	Original    resource.Object `json:"original,omitempty"`
	Verified    bool            `json:"verified"`
}

// Kind is an imported record's canonical singular resource type name, such as
// "person". Saved mappings and plans refuse aliases.
type Kind string

// ParseKind accepts only a canonical singular resource type name.
func ParseKind(name string) (Kind, error) {
	kind, found := resource.Find(name)
	if !found || kind.Singular != name {
		return "", fmt.Errorf("invalid record kind %q", name)
	}
	return Kind(name), nil
}

// Valid reports whether the kind is a canonical singular resource type name.
func (k Kind) Valid() bool {
	_, err := ParseKind(string(k))
	return err == nil
}

// Type returns the resource type of a valid kind.
func (k Kind) Type() resource.Type {
	kind, _ := resource.Find(string(k))
	return kind
}

type ImportIdentity struct {
	Source      string            `json:"source"`
	Kind        Kind              `json:"kind"`
	Handle      string            `json:"handle"`
	Identities  []resource.Object `json:"identities,omitempty"`
	Fingerprint string            `json:"fingerprint,omitempty"`
}
type ImportProvenance struct {
	Format          string             `json:"format"`
	SHA256          string             `json:"sha256"`
	ReviewHash      string             `json:"review_hash,omitempty"`
	Mappings        []ImportIdentity   `json:"mappings"`
	Omissions       []string           `json:"omissions"`
	Baseline        *collection.Bundle `json:"baseline"`
	BaselineSHA256  string             `json:"baseline_sha256"`
	ReviewedChanges []string           `json:"reviewed_changes"`
	ReviewedLinks   []string           `json:"reviewed_links,omitempty"`
}
