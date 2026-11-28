package planmodel

import (
	"github.com/Loufe/grmps/internal/resource"
)

// RecordEffect is one record's change as the server's transaction recorded it,
// in native form. Unknown marks a write whose stored result was not
// established; its Before and After are then the planned states.
type RecordEffect struct {
	Unknown bool            `json:"unknown_effects,omitempty"`
	Type    resource.Type   `json:"type"`
	Handle  string          `json:"handle"`
	Before  resource.Object `json:"before"`
	After   resource.Object `json:"after"`
}

// Outcome describes the result of execution, independently of the command's
// record summary. Affected contains only changes the server reported (or a
// readback established) and uncertain writes, never operations that were
// merely planned or rejected. Verified means every affected change was
// established.
type Outcome struct {
	Outcome      Status   `json:"outcome"`
	Affected     []Record `json:"affected"`
	Verified     bool     `json:"verified"`
	Recovery     []string `json:"recovery,omitempty"`
	DiffComplete *bool    `json:"diff_complete,omitempty"`
}

// Status is a write's or affected record's execution outcome.
type Status string

const (
	// Created, Updated and Deleted report an established record change.
	Created Status = "created"
	Updated Status = "updated"
	Deleted Status = "deleted"
	// Merged reports a verified native merge.
	Merged Status = "merged"
	// Unchanged reports a workflow that changed nothing or a request the
	// server rejected before committing anything.
	Unchanged Status = "unchanged"
	// Started reports a native job the server accepted and is still running.
	Started Status = "started"
	// Partial reports a workflow that stopped after established changes.
	Partial Status = "partial"
	// Uncertain reports a write whose result could not be established.
	Uncertain Status = "uncertain"
)

type Record struct {
	Type     string   `json:"type"`
	Handle   string   `json:"handle,omitempty"`
	GrampsID string   `json:"gramps_id,omitempty"`
	Outcome  Status   `json:"outcome"`
	Verified bool     `json:"verified"`
	Changed  []string `json:"changed,omitempty"`
}

// Single reports one affected record; its outcome and verification are the
// whole outcome's.
func Single(r Record, recovery ...string) Outcome {
	return Outcome{Outcome: r.Outcome, Affected: []Record{r}, Verified: r.Verified, Recovery: recovery}
}

// Failed marks the outcome of a workflow that stopped with an error: nothing
// is verified, and established changes make it partial unless it is already
// uncertain.
func (o Outcome) Failed() Outcome {
	o.Verified = false
	if o.Outcome != Uncertain && len(o.Affected) > 0 {
		o.Outcome = Partial
	}
	return o
}

// Incomplete reports a write that stopped partway or whose result is unknown.
func (o Outcome) Incomplete() bool {
	return o.Outcome == Partial || o.Outcome == Uncertain
}

// RecordDiff is one record's field changes: what a write changed or, in a preview, what it will change. Action is created, updated or deleted after a write, and create or update in a preview. Uncertain marks a change whose stored result was not established.
type RecordDiff struct {
	resource.RecordRef
	Action    string            `json:"action"`
	Changes   []resource.Object `json:"changes"`
	Uncertain bool              `json:"uncertain,omitempty"`
}
