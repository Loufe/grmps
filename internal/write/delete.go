package write

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
)

type DeleteCandidate struct {
	Record   resource.Object `json:"record"`
	Incoming []DeleteOwner   `json:"incoming"`
}

// DeleteOwner is a record referring to a deletion candidate, with the paths of its references and, when the deletion unlinks it, its full record.
type DeleteOwner struct {
	resource.RecordRef
	Paths  []string        `json:"paths"`
	Record resource.Object `json:"record,omitzero"`
}

type DeletePlan struct {
	Type    resource.Type     `json:"type"`
	Server  string            `json:"server"`
	Tree    string            `json:"tree"`
	Unlink  bool              `json:"unlink,omitempty"`
	Records []DeleteCandidate `json:"records"`
}

// PrepareDelete reads each record to delete and its incoming references. With
// unlink, each reference also holds its owner's full record, so the review
// covers the owners the server will change.
func PrepareDelete(ctx context.Context, client *gramps.Client, kind resource.Type, refs []string, unlink bool) (DeletePlan, error) {
	plan := DeletePlan{Type: kind, Unlink: unlink, Records: []DeleteCandidate{}}
	if len(refs) == 0 {
		return plan, fmt.Errorf("deletion needs at least one record")
	}
	var err error
	plan.Server, plan.Tree, err = endpoint.Binding(ctx, client)
	if err != nil {
		return plan, err
	}
	lookup := resource.NewLookup(client)
	seen := map[string]bool{}
	for _, ref := range refs {
		record, err := lookup.Find(ctx, kind, ref)
		if err != nil {
			return plan, err
		}
		handle := record.Str("handle")
		if seen[handle] {
			return plan, fmt.Errorf("deletion selects %s %s more than once", kind.Singular, handle)
		}
		seen[handle] = true
		incoming, err := deleteIncoming(ctx, client, lookup, kind, handle, unlink)
		if err != nil {
			return plan, err
		}
		plan.Records = append(plan.Records, DeleteCandidate{Record: record, Incoming: incoming})
	}
	return plan, nil
}

// deleteIncoming shares the plan's lookup so records referencing several
// candidates are read once.
func deleteIncoming(ctx context.Context, client *gramps.Client, lookup *resource.Lookup, kind resource.Type, handle string, unlink bool) ([]DeleteOwner, error) {
	incoming, err := resource.Incoming(ctx, client, kind, handle)
	if err != nil {
		return nil, err
	}
	if err := lookup.BatchReferences(ctx, incoming); err != nil {
		return nil, err
	}
	out := []DeleteOwner{}
	for _, ref := range incoming {
		record, err := lookup.ByHandle(ctx, ref.Type, ref.Handle)
		if err != nil {
			return nil, err
		}
		owner := DeleteOwner{RecordRef: resource.RefOf(ref.Type, record), Paths: resource.ReferenceLocations(record, kind, handle)}
		owner.Handle = ref.Handle
		if unlink {
			owner.Record = record
		}
		out = append(out, owner)
	}
	return out, nil
}

func (plan DeletePlan) ReviewHash() (string, error) { return planmodel.Hash(plan) }

// Validate refuses incoming references unless the plan unlinks notes. The
// server removes a deleted note from its owners' note lists but never from
// another note's link styles, so a note referring to it still blocks.
func (plan DeletePlan) Validate() error {
	if plan.Unlink && plan.Type != resource.Notes {
		return fault.InvalidInput(fmt.Errorf("only notes can be unlinked on deletion, not %s", plan.Type.Name))
	}
	for _, candidate := range plan.Records {
		id := candidate.Record.Str("gramps_id")
		if len(candidate.Incoming) > 0 && !plan.Unlink {
			return fault.InvalidInput(fmt.Errorf("%s %s has incoming references; inspect delete --dry-run and unlink first", plan.Type, id))
		}
		for _, owner := range candidate.Incoming {
			if owner.Type == resource.Notes.Singular {
				return fault.InvalidInput(fmt.Errorf("note %s is linked from note %s, which deletion does not clean; edit that note first", id, owner.GrampsID))
			}
			if list := repeatedList(owner.Paths); list != "" {
				return fault.InvalidInput(fmt.Errorf("%s %s lists note %s more than once in %s, and the server removes only one; edit it to list the note once first", owner.Type, owner.GrampsID, id, list))
			}
		}
	}
	return nil
}

// repeatedList returns a list holding more than one of paths, which Gramps
// would clean only once (gramps/gen/lib/notebase.py remove_note).
func repeatedList(paths []string) string {
	seen := map[string]bool{}
	for _, path := range paths {
		list := path
		if i := strings.LastIndex(path, "["); i > 0 && strings.HasSuffix(path, "]") {
			list = path[:i]
		}
		if seen[list] {
			return list
		}
		seen[list] = true
	}
	return ""
}

// RecordChanges counts the records the deletion changes: each deleted record
// and each distinct owner losing a reference.
func (plan DeletePlan) RecordChanges() int {
	owners := map[string]bool{}
	for _, candidate := range plan.Records {
		for _, owner := range candidate.Incoming {
			owners[deleteOwnerKey(owner)] = true
		}
	}
	return len(plan.Records) + len(owners)
}

func deleteOwnerKey(owner DeleteOwner) string {
	return owner.Type + "/" + owner.Handle
}

// StepLabels identifies each deletion for receipts and failure details.
func (plan DeletePlan) StepLabels() []StepLabel {
	labels := make([]StepLabel, len(plan.Records))
	for i, candidate := range plan.Records {
		labels[i] = StepLabel{Action: "delete", RecordRef: resource.RefOf(plan.Type, candidate.Record)}
	}
	return labels
}

// Deletion reviews deleting options.Refs. The caller's Check and every
// candidate are checked fresh under the shared write lock before the first
// deletion, then each deletion rechecks its own full record and backlinks and
// verifies every native transaction effect, including target absence and
// related record changes.
func Deletion(options DeleteOptions) Reviewed[DeletePlan] {
	return Reviewed[DeletePlan]{
		Prepare: func(ctx context.Context, client *gramps.Client) (DeletePlan, error) {
			if options.Check != nil {
				if err := options.Check(ctx, client); err != nil {
					return DeletePlan{}, err
				}
			}
			return PrepareDelete(ctx, client, options.Kind, options.Refs, options.Unlink)
		},
		Stale:    "deletion candidates or their references changed since review; no deletion sent",
		Dispatch: deleteBatch,
	}
}

func deleteBatch(ctx context.Context, session *Session, plan DeletePlan) (Result, error) {
	if err := plan.Validate(); err != nil {
		return Result{}, err
	}
	change, err := session.Declare(plan.RecordChanges())
	if err != nil {
		return Result{}, err
	}
	kind := plan.Type
	owners := map[string]resource.Object{}
	for _, candidate := range plan.Records {
		for _, owner := range candidate.Incoming {
			owners[deleteOwnerKey(owner)] = owner.Record
		}
	}
	result, err := session.RunBatch(ctx, change, plan.StepLabels(), func(i int) (Result, error) {
		if plan.Unlink {
			return session.deleteUnlinked(ctx, change, kind, plan.Records[i], owners)
		}
		return session.DeleteRecord(ctx, change, kind, plan.Records[i].Record)
	})
	if progress, ok := result.Value.(BatchProgress); ok && err == nil && len(plan.Records) == 1 {
		ref := resource.RefOf(kind, plan.Records[0].Record)
		result.Value = DeleteResult{BatchProgress: progress, RecordRef: &ref}
	}
	return result, err
}

// DeleteResult reports a deletion batch and, when it deleted one record, that record.
type DeleteResult struct {
	BatchProgress
	*resource.RecordRef
}

func (r DeleteResult) WriteText(w io.Writer) error {
	p := output.NewText(w)
	if r.RecordRef != nil {
		p.Document(*r.RecordRef)
	}
	p.Document(r.BatchProgress)
	return p.Err()
}

type DeleteOptions struct {
	Kind resource.Type
	Refs []string
	// Unlink lets the server remove deleted notes from their owners.
	Unlink bool
	// Check, when set, is a fresh check of state the plan relies on.
	Check  func(context.Context, *gramps.Client) error
	Expect string
	DryRun bool
}

// DeletePreview lists the deletion candidates. A single candidate is also its record and incoming references.
type DeletePreview struct {
	PreviewHead
	Action string `json:"action"`
	Type   string `json:"type"`
	resource.Listing[DeleteCandidate]
	RecordChanges int  `json:"record_changes"`
	CanApply      bool `json:"can_apply"`
	*DeleteCandidate
}

func (v DeletePreview) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line("Delete", v.Type)
	p.Fields(output.Field("Record changes", v.RecordChanges), output.Field("Can apply", v.CanApply))
	v.Listing.RenderText(p, "Records", "", []string{"ID", "Name", "Incoming"}, func(candidate DeleteCandidate) []string {
		return []string{candidate.Record.Str("gramps_id"), deletionLabel(v.Type, candidate.Record), strconv.Itoa(len(candidate.Incoming))}
	})
	for _, candidate := range v.Records {
		if len(candidate.Incoming) == 0 {
			continue
		}
		p.Section("Incoming references to "+candidate.Record.Str("gramps_id"), len(candidate.Incoming), func(p *output.Layout) {
			for _, owner := range candidate.Incoming {
				p.Line(owner.TextLabel(), strings.Join(owner.Paths, ", "))
			}
		})
	}
	v.PreviewHead.RenderText(p)
	return p.Err()
}

func deletionLabel(kind string, record resource.Object) string {
	if kind == "person" {
		return resource.NameText(record.Obj("primary_name"))
	}
	for _, key := range []string{"name", "title", "description", "desc", "page", "type"} {
		if label := record.Str(key); label != "" {
			return label
		}
	}
	return ""
}

func (plan DeletePlan) Preview(hash string) output.Text {
	preview := DeletePreview{PreviewHead: PreviewHead{DryRun: true, ReviewHash: hash}, Action: "delete", Type: plan.Type.Singular, Listing: resource.CompleteListing(plan.Records), RecordChanges: plan.RecordChanges(), CanApply: plan.Validate() == nil}
	if len(plan.Records) == 1 {
		preview.DeleteCandidate = &plan.Records[0]
	}
	return preview
}

func (runtime Runtime) Delete(ctx context.Context, options DeleteOptions) (Result, error) {
	return Deletion(options).Run(ctx, runtime, Review{Expect: options.Expect, DryRun: options.DryRun, Required: true})
}
