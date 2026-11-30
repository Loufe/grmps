package planmodel

import (
	"slices"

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
	Outcome      Status       `json:"outcome"`
	Affected     []Record     `json:"affected"`
	Verified     bool         `json:"verified"`
	Recovery     []string     `json:"recovery,omitempty"`
	DiffComplete *bool        `json:"diff_complete,omitempty"`
	RecoveryText RecoveryText `json:"-"`
}

// RecoveryText gives one instruction a shell-safe text version while keeping
// the wording of the saved JSON receipt.
type RecoveryText struct {
	Instruction, Display string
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

// Add combines parts, later parts of the same workflow in order, into o in
// one pass. A record several parts affected appears once, at its first
// position: it is uncertain if any part left it so, verified only if every
// part verified it, keeps a creation unless a later part deleted it, keeps its
// outcome when a later part left it unchanged and lists every changed field.
// A record without a handle is an uncertain creation, at which every workflow
// stops, so it is one record of its type.
func (o Outcome) Add(parts ...Outcome) Outcome {
	affected := make([]Record, 0, len(o.Affected))
	positions := make(map[[2]string]int, len(o.Affected))
	record := func(r Record) {
		key := [2]string{r.Type, r.Handle}
		if i, found := positions[key]; found {
			affected[i] = affected[i].add(r)
			return
		}
		positions[key] = len(affected)
		affected = append(affected, r)
	}
	for _, r := range o.Affected {
		record(r)
	}
	for _, next := range parts {
		for _, r := range next.Affected {
			record(r)
		}
		o.Recovery = append(o.Recovery, next.Recovery...)
		if next.DiffComplete != nil && (o.DiffComplete == nil || !*next.DiffComplete) {
			o.DiffComplete = next.DiffComplete
		}
		o.Verified = o.Verified && next.Verified
		switch {
		case next.Outcome == Uncertain || o.Outcome == Uncertain:
			o.Outcome = Uncertain
		case next.Outcome == Partial || o.Outcome == Partial || !o.Verified && len(affected) > 0:
			o.Outcome = Partial
		case next.Outcome == Created || o.Outcome == Created:
			o.Outcome = Created
		case next.Outcome != Unchanged:
			o.Outcome = next.Outcome
		}
	}
	o.Affected = affected
	return o
}

func (r Record) add(next Record) Record {
	switch {
	case r.Outcome == Uncertain || next.Outcome == Uncertain:
		r.Outcome = Uncertain
	case next.Outcome != Unchanged && (r.Outcome != Created || next.Outcome == Deleted):
		r.Outcome = next.Outcome
	}
	r.Verified = r.Verified && next.Verified
	if next.GrampsID != "" {
		r.GrampsID = next.GrampsID
	}
	r.Changed = slices.Clone(r.Changed)
	for _, field := range next.Changed {
		if !slices.Contains(r.Changed, field) {
			r.Changed = append(r.Changed, field)
		}
	}
	return r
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
