package reconcile

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
)

type EvidenceVerification struct {
	NativeDiffComplete bool           `json:"native_diff_complete"`
	Plan               string         `json:"plan"`
	Verified           bool           `json:"verified"`
	Records            int            `json:"records_read"`
	Checks             map[string]int `json:"checks"`
	Findings           []string       `json:"findings"`
	Media              []CheckEntry   `json:"media"`
}

func (r EvidenceVerification) RenderText(p *output.Layout) {
	p.Fields(output.Field("Plan", r.Plan), output.Field("Verified", r.Verified), output.Field("Records read", r.Records))
	if !r.NativeDiffComplete {
		p.Line("Incomplete transaction history. Verification covers saved records and evidence only. Inspect history for other effects.")
	}
	for _, name := range slices.Sorted(maps.Keys(r.Checks)) {
		p.Line(strings.ReplaceAll(name, "_", " "), fmt.Sprint(r.Checks[name]))
	}
	for _, finding := range r.Findings {
		p.Line(finding)
	}
	renderCheckEntries(p, "Media", r.Media)
}

type verificationRecords map[resource.Reference]resource.Object

func (records verificationRecords) read(ctx context.Context, client *gramps.Client, targets verificationRecords) error {
	for _, kind := range resource.Types {
		var handles []string
		for ref := range targets {
			if _, read := records[ref]; ref.Type == kind && !read {
				handles = append(handles, ref.Handle)
			}
		}
		slices.Sort(handles)
		batch, err := resource.StoredBatch(ctx, client, kind, handles, nil, nil)
		if err != nil {
			return err
		}
		for _, handle := range handles {
			record := batch[handle]
			if record == nil {
				return fmt.Errorf("%s %s is missing or unavailable", kind.Singular, handle)
			}
			records[resource.Reference{Type: kind, Handle: handle}] = record
		}
	}
	return nil
}

func (records verificationRecords) add(kind resource.Type, record resource.Object) {
	records[resource.Reference{Type: kind, Handle: record.Str("handle")}] = record
}

func (records verificationRecords) ordered() []resource.Reference {
	return slices.SortedFunc(maps.Keys(records), func(a, b resource.Reference) int {
		if cmp := a.Type.Compare(b.Type); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.Handle, b.Handle)
	})
}

func verificationSnapshots(plan planmodel.Reconciliation) (verificationRecords, error) {
	expected := verificationRecords{}
	for _, step := range plan.Steps {
		if step.Stored.Str("handle") != step.After.Str("handle") {
			return nil, fmt.Errorf("completed %s %s has no saved readback", step.Type.Singular, step.After.Str("handle"))
		}
		expected.add(step.Type, step.Stored)
	}
	for _, family := range plan.Families {
		if family.Stored.Str("handle") != family.After.Str("handle") {
			return nil, fmt.Errorf("completed family %s has no saved readback", family.After.Str("handle"))
		}
		expected.add(resource.Families, family.Stored)
	}
	for _, effect := range plan.NativeEffects {
		ref := resource.Reference{Type: effect.Type, Handle: effect.Handle}
		// A completed step's rendered readback supersedes the uncertain
		// dispatch for this target only. Never verify a planned effect as fact.
		if effect.After == nil || effect.Unknown && expected[ref] == nil {
			return nil, fmt.Errorf("native effect on %s %s has no verified final snapshot", effect.Type.Singular, effect.Handle)
		}
		if expected[ref] == nil {
			expected[ref] = effect.After
		}
	}
	return expected, nil
}

func VerifyEvidence(ctx context.Context, client *gramps.Client, plan planmodel.Reconciliation, path string, rehash bool) (EvidenceVerification, error) {
	report := EvidenceVerification{Plan: path, Checks: map[string]int{}, Findings: []string{}, Media: []CheckEntry{}}
	report.NativeDiffComplete = (plan.NativeDiffComplete == nil || *plan.NativeDiffComplete) && !slices.ContainsFunc(plan.NativeEffects, func(effect planmodel.RecordEffect) bool { return effect.Unknown })
	status := Status(plan)
	if !status.Complete {
		return report, fmt.Errorf("plan is %s; inspect reconcile status and finish recovery or apply before verifying", status.NextPhase)
	}
	if len(plan.Merges) > 0 {
		return report, fmt.Errorf("plan contains merges; review merge effects directly")
	}
	if err := checkReconciliationBinding(ctx, client, plan); err != nil {
		return report, err
	}
	expected, err := verificationSnapshots(plan)
	if err != nil {
		return report, err
	}
	current := verificationRecords{}
	if err := current.read(ctx, client, expected); err != nil {
		return report, err
	}
	if err := report.compareSnapshots(expected, current); err != nil {
		return report, err
	}
	if err := report.verifyLinks(ctx, client, plan, expected, current, rehash); err != nil {
		return report, err
	}
	report.Records = len(current)
	report.Verified = len(report.Findings) == 0
	if !report.Verified {
		return report, fmt.Errorf("evidence verification found %d issues", len(report.Findings))
	}
	return report, nil
}

func (r *EvidenceVerification) compareSnapshots(expected, current verificationRecords) error {
	for _, ref := range expected.ordered() {
		r.Checks["stored_records"]++
		field, err := reconciliationSnapshotDifference(expected[ref], current[ref], true)
		if err != nil {
			return err
		}
		if field != "" {
			r.Findings = append(r.Findings, fmt.Sprintf("%s changed since apply (%s)", resource.RefOf(ref.Type, current[ref]).TextLabel(), ref.Type.Kind().FieldLabel(field)))
		}
	}
	return nil
}

func addVerificationLinks(targets verificationRecords, roots verificationRecords) error {
	for ref, record := range roots {
		if err := resource.VisitReferences(record, ref.Type, func(kind resource.Type, handle string) error {
			switch kind {
			case resource.Events, resource.People, resource.Families, resource.Media, resource.Citations, resource.Sources, resource.Notes:
				targets[resource.Reference{Type: kind, Handle: handle}] = nil
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

// VisitReferences covers editable fields. Memberships are maintained by
// the family API, so read their opposite endpoints explicitly.
func addMembershipTargets(targets, roots verificationRecords) {
	for ref, record := range roots {
		switch ref.Type {
		case resource.Families:
			for _, member := range planmodel.FamilyMembershipTargets(nil, record) {
				targets[resource.Reference{Type: resource.People, Handle: member.Handle}] = nil
			}
		case resource.People:
			for _, list := range []string{"family_list", "parent_family_list"} {
				for _, handle := range resource.HandleValues(record, list) {
					targets[resource.Reference{Type: resource.Families, Handle: handle}] = nil
				}
			}
		}
	}
}

func (r *EvidenceVerification) verifyLinks(ctx context.Context, client *gramps.Client, plan planmodel.Reconciliation, expected, current verificationRecords, rehash bool) error {
	targets := verificationRecords{}
	addMembershipTargets(targets, current)
	if err := addVerificationLinks(targets, current); err != nil {
		return err
	}
	for _, upload := range plan.Uploads {
		targets[resource.Reference{Type: resource.Media, Handle: upload.Handle}] = nil
	}
	for _, family := range plan.Families {
		for _, member := range family.People {
			targets[resource.Reference{Type: resource.People, Handle: member.Handle}] = nil
		}
	}
	for _, result := range plan.Results {
		kind, _ := resource.Find(result.Type)
		targets[resource.Reference{Type: kind, Handle: result.Handle}] = nil
	}
	if err := current.read(ctx, client, targets); err != nil {
		return err
	}
	for _, key := range slices.Sorted(maps.Keys(plan.Results)) {
		result := plan.Results[key]
		kind, _ := resource.Find(result.Type)
		if current[resource.Reference{Type: kind, Handle: result.Handle}].Str("gramps_id") != result.GrampsID {
			r.Findings = append(r.Findings, fmt.Sprintf("result %s no longer has saved ID %s", key, result.GrampsID))
		}
	}
	r.verifyFamilyLinks(plan, expected, current)
	scope, err := verificationEvidenceScope(plan, expected)
	if err != nil {
		return err
	}
	return r.verifyMedia(ctx, client, plan.Uploads, scope, current, rehash)
}

func (r *EvidenceVerification) verifyFamilyLinks(plan planmodel.Reconciliation, expected, current verificationRecords) {
	for _, ref := range expected.ordered() {
		switch ref.Type {
		case resource.Families:
			r.verifyMembers(ref.Handle, planmodel.FamilyMembershipTargets(nil, current[ref]), current)
		case resource.People:
			r.verifyPersonLinks(ref, current)
		}
	}
	for _, family := range plan.Families {
		for _, member := range family.People {
			if !member.Present {
				r.verifyMembers(family.After.Str("handle"), []planmodel.FamilyPerson{member}, current)
			}
		}
	}
}

func (r *EvidenceVerification) verifyPersonLinks(ref resource.Reference, current verificationRecords) {
	person := current[ref]
	for _, list := range []string{"family_list", "parent_family_list"} {
		for _, handle := range resource.HandleValues(person, list) {
			family := current[resource.Reference{Type: resource.Families, Handle: handle}]
			if !slices.ContainsFunc(planmodel.FamilyMembershipTargets(nil, family), func(member planmodel.FamilyPerson) bool {
				return member.Handle == ref.Handle && member.List == list
			}) {
				r.Findings = append(r.Findings, fmt.Sprintf("person %s has inconsistent %s membership in family %s", ref.Handle, list, handle))
			}
		}
	}
	refs := resource.List(person["event_ref_list"])
	indices, err := resource.PrimaryEventIndices(person, len(refs))
	if err != nil {
		r.Findings = append(r.Findings, fmt.Sprintf("person %s: %s", ref.Handle, err))
		return
	}
	for _, field := range resource.PrimaryEventFields {
		i := indices[field]
		if i < 0 {
			continue
		}
		r.Checks["primary_events"]++
		link := refs[i]
		event := current[resource.Reference{Type: resource.Events, Handle: link.Str("ref")}]
		if err := resource.ValidateEventSelection(event.Str("type"), link.Str("role"), strings.TrimSuffix(field, "_ref_index")); err != nil {
			r.Findings = append(r.Findings, fmt.Sprintf("%s: %s", person.Str("gramps_id"), err))
		}
	}
}

func (r *EvidenceVerification) verifyMembers(handle string, members []planmodel.FamilyPerson, current verificationRecords) {
	for _, member := range members {
		r.Checks["family_memberships"]++
		person := current[resource.Reference{Type: resource.People, Handle: member.Handle}]
		if person == nil || slices.Contains(resource.HandleValues(person, member.List), handle) != member.Present {
			r.Findings = append(r.Findings, fmt.Sprintf("family %s has inconsistent %s membership on person %s", handle, member.List, member.Handle))
		}
	}
}

func verificationEvidenceScope(plan planmodel.Reconciliation, expected verificationRecords) (verificationRecords, error) {
	scope := maps.Clone(expected)
	for _, step := range plan.Steps {
		previous, added := verificationRecords{}, verificationRecords{}
		if err := addVerificationLinks(previous, verificationRecords{{Type: step.Type}: step.Before}); err != nil {
			return nil, err
		}
		if err := addVerificationLinks(added, verificationRecords{{Type: step.Type}: step.Stored}); err != nil {
			return nil, err
		}
		for ref := range added {
			if _, present := previous[ref]; !present {
				scope[ref] = nil
			}
		}
	}
	for _, upload := range plan.Uploads {
		scope[resource.Reference{Type: resource.Media, Handle: upload.Handle}] = nil
	}
	return scope, nil
}

func (r *EvidenceVerification) verifyMedia(ctx context.Context, client *gramps.Client, uploads []planmodel.SavedUpload, scope, current verificationRecords, rehash bool) error {
	lookup := resource.NewLookup(client)
	var media []resource.Reference
	for _, ref := range scope.ordered() {
		if ref.Type == resource.Media {
			media = append(media, ref)
		}
	}
	incoming := map[string][]resource.Reference{}
	if err := lookup.ReadIncoming(ctx, media, incoming); err != nil {
		return err
	}
	targets := verificationRecords{}
	for _, owners := range incoming {
		for _, owner := range owners {
			targets[owner] = nil
			if owner.Type == resource.Citations {
				scope[owner] = nil
			}
		}
	}
	if err := current.read(ctx, client, targets); err != nil {
		return err
	}
	for _, ref := range media {
		for _, handle := range resource.HandleValues(current[ref], "citation_list") {
			citation := resource.Reference{Type: resource.Citations, Handle: handle}
			targets[citation], scope[citation] = nil, nil
		}
	}
	if err := current.read(ctx, client, targets); err != nil {
		return err
	}
	evidence := verificationRecords{}
	for _, ref := range scope.ordered() {
		if ref.Type == resource.Media || ref.Type == resource.Citations {
			evidence[ref] = current[ref]
		}
	}
	if err := addVerificationLinks(targets, evidence); err != nil {
		return err
	}
	if err := current.read(ctx, client, targets); err != nil {
		return err
	}
	for _, ref := range evidence.ordered() {
		if ref.Type == resource.Citations {
			r.Checks["citations"]++
			citation := current[ref]
			source := current[resource.Reference{Type: resource.Sources, Handle: citation.Str("source_handle")}]
			if strings.TrimSpace(citation.Str("page")) == "" || strings.TrimSpace(source.Str("title")) == "" {
				r.Findings = append(r.Findings, resource.RefOf(ref.Type, citation).TextLabel()+": review source and locator")
			}
		}
	}
	for _, ref := range media {
		r.Checks["media_metadata"]++
		r.verifyMediaMetadata(current[ref], incoming[ref.Type.Name+"/"+ref.Handle], current)
		if !slices.ContainsFunc(uploads, func(upload planmodel.SavedUpload) bool { return upload.Handle == ref.Handle }) {
			r.Media = append(r.Media, CheckEntry{RecordRef: resource.RefOf(ref.Type, current[ref]), State: "record read", Message: "no saved digest receipt"})
		}
	}
	for _, upload := range uploads {
		if err := r.verifyUpload(ctx, client, upload, current, rehash); err != nil {
			return err
		}
	}
	return nil
}

func (r *EvidenceVerification) verifyMediaMetadata(media resource.Object, owners []resource.Reference, current verificationRecords) {
	label := resource.RefOf(resource.Media, media).TextLabel()
	attached, locator := false, false
	notes := resource.HandleValues(media, "note_list")
	for _, handle := range resource.HandleValues(media, "citation_list") {
		citation := current[resource.Reference{Type: resource.Citations, Handle: handle}]
		locator = locator || strings.TrimSpace(citation.Str("page")) != "" && citation.Str("source_handle") != ""
		notes = append(notes, resource.HandleValues(citation, "note_list")...)
	}
	for _, owner := range owners {
		record := current[owner]
		if !slices.Contains(resource.ReferenceHandles(record, "media_list"), media.Str("handle")) {
			continue
		}
		attached = true
		if owner.Type == resource.Citations {
			locator = locator || strings.TrimSpace(record.Str("page")) != "" && record.Str("source_handle") != ""
			notes = append(notes, resource.HandleValues(record, "note_list")...)
		}
	}
	if !attached {
		r.Findings = append(r.Findings, label+": missing a verified owner attachment")
	}
	if strings.TrimSpace(media.Str("desc")) == "" || resource.AttributeValue(media, resource.OriginalFilenameAttribute) == "" || resource.AttributeValue(media, resource.ProvenanceAttribute) == "" {
		r.Findings = append(r.Findings, label+": review title, original filename and provenance")
	}
	if !locator {
		r.Findings = append(r.Findings, label+": missing a linked citation with a source and locator")
	}
	if strings.HasPrefix(media.Str("mime"), "image/") || media.Str("mime") == "application/pdf" {
		r.Checks["transcription_declarations"]++
		if !slices.ContainsFunc(notes, func(handle string) bool {
			note := current[resource.Reference{Type: resource.Notes, Handle: handle}]
			_, checked := resource.TranscriptionStatus(note)
			return checked
		}) {
			r.Findings = append(r.Findings, label+": review whether the image contains text and attach a checked transcription where applicable")
		}
	}
}

func (r *EvidenceVerification) verifyUpload(ctx context.Context, client *gramps.Client, upload planmodel.SavedUpload, current verificationRecords, rehash bool) error {
	media := current[resource.Reference{Type: resource.Media, Handle: upload.Handle}]
	entry := CheckEntry{RecordRef: resource.RefOf(resource.Media, media), State: "historical digest receipt", Message: upload.SHA256}
	for _, field := range []string{"handle", "gramps_id", "path", "mime", "checksum"} {
		if media.Str(field) != upload.Original.Str(field) || media.Str(field) == "" {
			r.Findings = append(r.Findings, entry.TextLabel()+": saved upload identity differs in "+field)
			return nil
		}
	}
	if rehash {
		if _, err := resource.VerifyMediaDigest(ctx, client, upload.Handle, fileinput.FileDigest{SHA256: upload.SHA256, Bytes: upload.Bytes}); err != nil {
			return err
		}
		entry.State = "live digest verified"
	}
	r.Media = append(r.Media, entry)
	return nil
}
