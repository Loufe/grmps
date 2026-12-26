package audit

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/schema"
)

func auditText(text string) string {
	text = strings.TrimSpace(resource.DecodeHTMLEntities(text))
	text = strings.TrimSpace(strings.TrimPrefix(text, "Note:"))
	return strings.Join(strings.Fields(text), " ")
}

// Semantic keys retain unknown metadata and do not treat a shared image or a
// boilerplate page as proof that two citations make the same assertion.
func (d *auditData) semantic(snapshot resource.RecordSnapshot) (resource.Object, error) {
	record, err := resource.Clone(snapshot.Record)
	if err != nil {
		return nil, err
	}
	for _, field := range slices.Concat(schema.ServerManaged, []string{"_class"}) {
		delete(record, field)
	}
	if snapshot.Type == resource.Citations {
		identity, err := d.sourceIdentity(record.Str("source_handle"))
		if err != nil {
			return nil, err
		}
		record["source_handle"] = identity
	}
	if handles := resource.HandleValues(record, "note_list"); len(handles) > 0 {
		notes := []string{}
		for _, handle := range handles {
			key, err := memo(&d.noteKeys, handle, func() (string, error) { return d.noteKey(handle) })
			if err != nil {
				return nil, err
			}
			notes = append(notes, key)
		}
		slices.Sort(notes)
		record["note_list"] = resource.StringArray(notes)
	}
	return record, nil
}

// noteKey digests a note's content with its text normalized, for comparing the
// records holding it.
func (d *auditData) noteKey(handle string) (string, error) {
	note := d.get(resource.Notes, handle)
	if note == nil {
		return "", fmt.Errorf("audit note %s was not read", handle)
	}
	copy, err := resource.Clone(note)
	if err != nil {
		return "", err
	}
	for _, field := range []string{"handle", "gramps_id", "change", "_class"} {
		delete(copy, field)
	}
	if copy.Obj("text") == nil {
		return "", fmt.Errorf("audit note %s has no native styled text", handle)
	}
	copy.Obj("text")["string"] = auditText(copy.Obj("text").Str("string"))
	return resource.Digest(copy)
}

// duplicateIdentity returns the record's identity under its collection's
// duplicate rule, or "" when the rule does not compare it: short or
// boilerplate notes, media without a stored checksum, weakly identified sources
// and citations without a source or with a generic locator.
func (d *auditData) duplicateIdentity(snapshot resource.RecordSnapshot) (string, error) {
	record := snapshot.Record
	switch snapshot.Type {
	case resource.Notes:
		text := record.Obj("text").Str("string")
		normalized := auditText(text)
		// Migration metadata and repeated short boilerplate are not duplicate
		// genealogical assertions, even when attached to related records.
		if utf8.RuneCountInString(normalized) < 80 || strings.HasPrefix(normalized, collection.OriginalDatePrefix) || strings.Contains(text, "Source fields:") {
			return "", nil
		}
		return resource.Digest([]string{noteType(record), normalized})
	case resource.Media:
		if record.Str("checksum") == "" || record.Str("mime") == "" {
			return "", nil
		}
		return record.Str("mime") + "/" + record.Str("checksum"), nil
	case resource.Sources:
		if weakSourceIdentity(record) {
			return "", nil
		}
	case resource.Citations:
		if record.Str("source_handle") == "" || d.genericLocator(record) {
			return "", nil
		}
	default:
		return "", nil
	}
	value, err := d.semantic(snapshot)
	if err != nil {
		return "", err
	}
	return resource.Digest(value)
}

func (d *auditData) sourceIdentity(handle string) (string, error) {
	return memo(&d.sourceIDs, handle, func() (string, error) { return d.computeSourceIdentity(handle) })
}

func (d *auditData) computeSourceIdentity(handle string) (string, error) {
	source, err := resource.Clone(d.get(resource.Sources, handle))
	if err != nil {
		return "", err
	}
	if source == nil {
		return "handle:" + handle, nil
	}
	if weakSourceIdentity(source) {
		return "handle:" + handle, nil
	}
	for _, field := range slices.Concat(schema.ServerManaged, []string{"_class", "note_list", "media_list", "tag_list"}) {
		delete(source, field)
	}
	return resource.Digest(source)
}

// weakSourceIdentity reports a generic title that cannot distinguish two
// registers or editions without an author, publication or repository.
func weakSourceIdentity(source resource.Object) bool {
	return len(strings.TrimSpace(source.Str("title"))) < 5 || source.Str("author") == "" && source.Str("pubinfo") == "" && len(resource.List(source["reporef_list"])) == 0
}

// scanDuplicates groups the selected records of the rule's collection by
// duplicate identity. Identities are computed only for enabled rules.
func scanDuplicates(r *auditReporter, rule auditRule, add findingAdder) error {
	d := r.data
	groups := map[string][]resource.RecordSnapshot{}
	for snapshot := range d.inspected(rule.collection) {
		identity, err := d.duplicateIdentity(snapshot)
		if err != nil {
			return err
		}
		if identity != "" {
			groups[identity] = append(groups[identity], snapshot)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(groups)) {
		group := groups[key]
		if len(group) < 2 {
			continue
		}
		if err := rule.duplicates(r, group, add); err != nil {
			return err
		}
	}
	return nil
}

// duplicateBasis reports each duplicate group as one finding on basis.
func duplicateBasis(basis string) duplicateCheck {
	return func(_ *auditReporter, group []resource.RecordSnapshot, add findingAdder) error {
		return add("", resource.Object{"basis": basis}, group...)
	}
}

// Only references that agree on these literal fields can share a complete
// event and participation key. Skip cloning and hashing the other claims.
func (d *auditData) repeatedEventRefs(owner resource.Object) ([]resource.Object, error) {
	refs, _, err := owner.ObjectsField("event_ref_list")
	if err != nil {
		return nil, err
	}
	type signature struct{ kind, place, description, role string }
	first := map[signature]resource.Object{}
	var candidates []resource.Object
	for _, ref := range refs {
		event := d.get(resource.Events, ref.Str("ref"))
		if event == nil {
			return nil, fmt.Errorf("audit event %s was not read", ref.Str("ref"))
		}
		key := signature{event.Str("type"), event.Str("place"), event.Str("description"), ref.Str("role")}
		previous, found := first[key]
		if !found {
			first[key] = ref
			continue
		}
		if previous != nil {
			candidates = append(candidates, previous)
			first[key] = nil // already included
		}
		candidates = append(candidates, ref)
	}
	return candidates, nil
}

// Compare distinct native event identities only inside an inspected profile.
// Complete event and participation metadata are part of the key: roles,
// evidence, dates, privacy and unfamiliar qualifiers must all agree. These
// remain review candidates; equivalence is never authorization to merge.
func scanRepeatedEvents(r *auditReporter, _ auditRule, add findingAdder) error {
	d := r.data
	for owner := range d.inspected(resource.People, resource.Families) {
		groups := map[string]map[string]resource.RecordSnapshot{}
		participations := map[string][]resource.Object{}
		refs, err := d.repeatedEventRefs(owner.Record)
		if err != nil {
			return err
		}
		for _, ref := range refs {
			event := d.records[auditKey(resource.Events, ref.Str("ref"))]
			claim, err := d.semantic(event)
			if err != nil {
				return err
			}
			participation, err := resource.Clone(ref)
			if err != nil {
				return err
			}
			delete(participation, "ref")
			delete(participation, "_class")
			key, err := resource.Digest([]resource.Object{claim, participation})
			if err != nil {
				return err
			}
			if groups[key] == nil {
				groups[key] = map[string]resource.RecordSnapshot{}
			}
			groups[key][ref.Str("ref")] = event
			participations[key] = append(participations[key], ref)
		}
		for _, key := range slices.Sorted(maps.Keys(groups)) {
			group := groups[key]
			if len(group) < 2 {
				continue
			}
			records := []resource.RecordSnapshot{owner}
			handles := slices.Sorted(maps.Keys(group))
			previews := []any{}
			for i, handle := range handles {
				records = append(records, group[handle])
				if i > 0 {
					previews = append(previews, resource.StringArray([]string{"events", "merge", "handle:" + handles[0], "handle:" + handle, "--dry-run"}))
				}
			}
			details := resource.Object{"basis": "complete event claims and native participation metadata", "participation_hash": key, "profile": auditRecord(owner.Type, owner.Record), "references": participations[key], "merge_previews": previews, "survivor_requires_review": true, "all_owners_require_review": true}
			if err := add("event_ref_list", details, records...); err != nil {
				return err
			}
		}
	}
	return nil
}

var auditVitalTypes = []string{"Birth", "Baptism", "Christening", "Death", "Burial", "Cremation"}

// repeatedVitals reports a person holding more than one primary event of one
// vital type. Genuine conflicting claims may stay separate; import copies that
// split one claim's place and evidence across events also appear here, which
// event-duplicate's complete-claim key cannot match.
func scanRepeatedVitals(r *auditReporter, _ auditRule, add findingAdder) error {
	d := r.data
	for owner := range d.inspected(resource.People) {
		refs, _, err := owner.Record.ObjectsField("event_ref_list")
		if err != nil {
			return err
		}
		byType, selected := map[string][]resource.RecordSnapshot{}, map[string]bool{}
		for i, ref := range refs {
			handle := ref.Str("ref")
			event := d.records[auditKey(resource.Events, handle)]
			if event.Record == nil {
				return fmt.Errorf("audit event %s was not read", handle)
			}
			kind := event.Record.Str("type")
			if ref.Str("role") != "Primary" || !slices.Contains(auditVitalTypes, kind) || slices.ContainsFunc(byType[kind], func(s resource.RecordSnapshot) bool { return s.Record.Str("handle") == handle }) {
				continue
			}
			byType[kind] = append(byType[kind], event)
			selected[handle] = selected[handle] || resource.PrimaryEventAt(owner.Record, i) != ""
		}
		for _, kind := range slices.Sorted(maps.Keys(byType)) {
			events := byType[kind]
			if len(events) < 2 {
				continue
			}
			// The selected birth/death, then the best-cited event, leads the
			// merge previews; the survivor still requires review.
			slices.SortStableFunc(events, func(a, b resource.RecordSnapshot) int {
				if selected[a.Record.Str("handle")] != selected[b.Record.Str("handle")] {
					if selected[a.Record.Str("handle")] {
						return -1
					}
					return 1
				}
				if order := len(resource.HandleValues(b.Record, "citation_list")) - len(resource.HandleValues(a.Record, "citation_list")); order != 0 {
					return order
				}
				return strings.Compare(a.Record.Str("handle"), b.Record.Str("handle"))
			})
			rows, previews := []resource.Object{}, []any{}
			dateValues, places, descriptions := map[string]bool{}, map[string]bool{}, map[string]bool{}
			for i, event := range events {
				record := event.Record
				date := dates.DateText(record.Obj("date"))
				dateValues[date] = true
				if place := record.Str("place"); place != "" {
					places[place] = true
				}
				if description := strings.TrimSpace(record.Str("description")); description != "" {
					descriptions[description] = true
				}
				rows = append(rows, resource.Object{"gramps_id": record["gramps_id"], "handle": record["handle"], "date": date, "place_handle": record.Str("place"), "description": record.Str("description"), "citation_count": len(resource.HandleValues(record, "citation_list")), "selected": selected[record.Str("handle")]})
				if i > 0 {
					previews = append(previews, resource.StringArray([]string{"events", "merge", "handle:" + events[0].Record.Str("handle"), "handle:" + record.Str("handle"), "--dry-run"}))
				}
			}
			dateAgree := len(dateValues) == 1
			details := resource.Object{"type": kind, "events": rows, "dates_agree": dateAgree, "complementary": dateAgree && len(places) <= 1 && len(descriptions) <= 1, "merge_previews": previews, "survivor_requires_review": true}
			if err := add("event_ref_list", details, append([]resource.RecordSnapshot{owner}, events...)...); err != nil {
				return err
			}
		}
	}
	return nil
}

func (d *auditData) noteContexts(note resource.Object) (map[string]bool, error) {
	contexts := map[string]bool{}
	for _, owner := range d.owners[auditKey(resource.Notes, note.Str("handle"))] {
		contexts[auditKey(owner.Type, owner.Handle)] = true
		if owner.Type != resource.Citations {
			continue
		}
		citation := d.get(resource.Citations, owner.Handle)
		if citation == nil || d.genericLocator(citation) {
			continue
		}
		source, err := d.sourceIdentity(citation.Str("source_handle"))
		if err != nil {
			return nil, err
		}
		contexts["locator/"+source+"/"+strings.TrimSpace(citation.Str("page"))] = true
	}
	return contexts, nil
}

func (r *auditReporter) duplicateNotes(group []resource.RecordSnapshot, add findingAdder) error {
	parents := make([]int, len(group))
	for i := range parents {
		parents[i] = i
	}
	var root func(int) int
	root = func(i int) int {
		if parents[i] != i {
			parents[i] = root(parents[i])
		}
		return parents[i]
	}
	contexts := map[string]int{}
	for i, note := range group {
		keys, err := r.data.noteContexts(note.Record)
		if err != nil {
			return err
		}
		for key := range keys {
			if previous, ok := contexts[key]; ok {
				parents[root(i)] = root(previous)
			} else {
				contexts[key] = i
			}
		}
	}
	components := map[int][]resource.RecordSnapshot{}
	for i, note := range group {
		components[root(i)] = append(components[root(i)], note)
	}
	for _, component := range components {
		if len(component) < 2 {
			continue
		}
		exact := true
		text := component[0].Record.Obj("text").Str("string")
		for _, note := range component[1:] {
			exact = exact && note.Record.Obj("text").Str("string") == text
		}
		basis := "normalized import text (HTML decoding, Note: prefix, whitespace)"
		if exact {
			basis = "exact text"
		}
		if err := add("text.string", resource.Object{"basis": basis, "shared_evidence_context": true, "metadata_requires_review": true}, component...); err != nil {
			return err
		}
	}
	return nil
}

func checkFamilyEventLinkRepeated(r *auditReporter, family resource.Object, add findingAdder) error {
	for _, handle := range resource.RepeatedFamilyEventLinks(family) {
		details := resource.Object{"event_handle": handle}
		if event := r.data.get(resource.Events, handle); event != nil {
			details["event"] = auditRecord(resource.Events, event)
		}
		if err := add("event_ref_list", details); err != nil {
			return err
		}
	}
	return nil
}

// checkFamilyEventLinkMultiple reports the remaining repeated links, which
// may carry evidence or be deliberate participations, for review.
func checkFamilyEventLinkMultiple(r *auditReporter, family resource.Object, add findingAdder) error {
	plain := resource.RepeatedFamilyEventLinks(family)
	for _, repeat := range resource.RepeatedEventLinks(family) {
		if _, reported := slices.BinarySearch(plain, repeat.Handle); reported {
			continue
		}
		details := resource.Object{"event_handle": repeat.Handle, "roles": repeat.Roles}
		if event := r.data.get(resource.Events, repeat.Handle); event != nil {
			details["event"] = auditRecord(resource.Events, event)
		}
		if err := add("event_ref_list", details); err != nil {
			return err
		}
	}
	return nil
}
