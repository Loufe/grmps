// Package planmodel defines reviewed operations and durable saved models without executing writes.
package planmodel

import "github.com/Loufe/grmps/internal/resource"

// Operation is a reviewed reconciliation input, before reference resolution.
// Typed family and upload phases permit cycles through reciprocal membership
// without weakening the conflict rules for ordinary record writes.
type Operation struct {
	Task           *TaskInput        `json:"task,omitempty"`
	Type           string            `json:"type"`
	Key            string            `json:"key,omitempty"`
	Ref            string            `json:"ref,omitempty"`
	Input          resource.Object   `json:"input"`
	To             []string          `json:"to,omitempty"`
	EventLinks     []EventLinkInput  `json:"event_links,omitempty"`
	Family         *FamilyInput      `json:"family,omitempty"`
	Upload         *UploadInput      `json:"upload,omitempty"`
	MediaLinks     []MediaLinkInput  `json:"media_links,omitempty"`
	Names          []NameInput       `json:"names,omitempty"`
	URLs           []resource.Object `json:"urls,omitempty"`
	RepositoryRefs []resource.Object `json:"repository_refs,omitempty"`
	PersonRefs     []resource.Object `json:"person_refs,omitempty"`
	Transfer       *TransferInput    `json:"transfer,omitempty"`
	Merge          *MergeInput       `json:"merge,omitempty"`
}

// TransferInput moves one complete event reference between subjects. Role
// selects the reference when the old subject has several for the event.
type TransferInput struct {
	From         string `json:"from"`
	To           string `json:"to"`
	Role         string `json:"role,omitempty"`
	Primary      string `json:"primary,omitempty"`
	ClearPrimary bool   `json:"clear_primary,omitempty"`
}

// MergeInput is a reviewed native merge with an explicit survivor and the
// complete list of nonempty fields it may discard from Other.
type MergeInput struct {
	Survivor      string   `json:"survivor"`
	Other         string   `json:"other"`
	AcceptDiscard []string `json:"accept_discard,omitempty"`
}
type NameInput struct {
	Input   resource.Object `json:"input"`
	Primary bool            `json:"primary,omitempty"`
}
type FamilyInput struct {
	Father   *string           `json:"father,omitempty"`
	Mother   *string           `json:"mother,omitempty"`
	Children []resource.Object `json:"children,omitempty"`
}
type UploadInput struct {
	File   string `json:"file"`
	MIME   string `json:"mime,omitempty"`
	SHA256 string `json:"sha256,omitempty"`
	Bytes  int64  `json:"bytes,omitempty"`
}

// EventLinkInput keeps each participation's metadata on its subject reference.
// Input holds role, privacy and evidence. An omitted role uses the subject default; the planner supplies ref.
type EventLinkInput struct {
	To      string          `json:"to"`
	Input   resource.Object `json:"input,omitempty"`
	Primary string          `json:"primary,omitempty"`
}
type MediaLinkInput struct {
	To    string          `json:"to"`
	Input resource.Object `json:"input,omitempty"`
}

type TaskInput struct {
	Title           *string   `json:"title,omitempty"`
	Text            *string   `json:"text,omitempty"`
	Status          string    `json:"status,omitempty"`
	Priority        string    `json:"priority,omitempty"`
	Subjects        *[]string `json:"subjects,omitempty"`
	DescriptionNote string    `json:"description_note,omitempty"`
}
