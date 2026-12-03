package importplan

import (
	"context"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
)

type Issue struct {
	Code    string `json:"code"`
	Source  string `json:"source"`
	Message string `json:"message"`
}

func (i Issue) Key() string { return i.Code + ":" + i.Source }

type Prepared struct {
	IdentityDiagnostics  []resource.IdentityDiagnostic
	Comparison           *Comparison
	comparisonAttempted  bool
	Operations           []planmodel.Operation
	Issues               []Issue
	Mappings             []Match
	CitationAliases      map[string]string
	Guards               []resource.RecordSnapshot
	Corrections          []LinkCorrection
	FamilyCandidates     map[string][]FamilyCandidate
	SupportingCandidates map[string][]SupportingCandidate
}
type PrepareOptions struct {
	MediaRoot     string
	Accept        []string
	AcceptChanges []string
	CorrectLinks  []string
	Evidence      *EvidenceReview
}
type planner struct {
	client             *gramps.Client
	b                  collection.Bundle
	s                  *collection.Snapshot
	matches            map[string]*Match
	operations         []planmodel.Operation
	issues             []Issue
	aliases            map[string]string
	citationAliases    map[string]string
	reviewedCitations  map[string]resource.Object
	namePaths          map[string]string
	notes              map[string]bool
	primaryEvents      map[string]map[string]string
	correctedParents   map[string]bool
	retainedUnset      map[string]map[string]bool
	previousSnapshots  map[string]resource.Object
	previousSources    map[string]string
	previousCollection *collection.Snapshot
	lookup             *resource.Lookup
	options            PrepareOptions
}

func OperationKey(ref string) string {
	kind, id, has := strings.Cut(ref, ":")
	if has {
		if _, err := strconv.ParseUint(id, 10, 64); err == nil {
			return "src_" + kind + "_" + id
		}
	}
	return "src_x" + hex.EncodeToString([]byte(ref))
}

// ResultKey maps every source citation in a reviewed document group to the
// same reconciliation identity.
func (p Prepared) ResultKey(ref string) string {
	if owner := p.CitationAliases[ref]; owner != "" {
		return OperationKey(owner)
	}
	return OperationKey(ref)
}

// withoutVolatile copies a native record without server-managed and
// response-only fields, which change without any research edit.
func withoutVolatile(record resource.Object) (resource.Object, error) {
	copied, err := resource.Clone(record)
	if err != nil {
		return nil, err
	}
	for _, key := range []string{"change", "_class", "profile", "extended", "backlinks"} {
		delete(copied, key)
	}
	return copied, nil
}

func sameSnapshot(a, b resource.Object) bool {
	left, leftErr := withoutVolatile(a)
	right, rightErr := withoutVolatile(b)
	return leftErr == nil && rightErr == nil && reflect.DeepEqual(left, right)
}
func (p *planner) issue(code, ref, message string) {
	p.issues = append(p.issues, Issue{code, ref, message})
}
func (p Prepared) ValidateReview(accept []string) error {
	if keys := unacknowledged(p.omissionReviews(), accept); len(keys) > 0 {
		return fmt.Errorf("review required for %s; inspect import prepare --dry-run and acknowledge each with --accept-omission CODE:SOURCE", strings.Join(keys, ", "))
	}
	return nil
}

// linkPrivate reports a reference's own privacy, false when the source does
// not express it.
func linkPrivate(l collection.Link) bool { return l.Private != nil && *l.Private }
func (p *planner) subject(ref string) string {
	r, err := p.s.Get(ref)
	if err != nil {
		return ""
	}
	if r.Kind == "name" {
		return p.namePaths[ref]
	}
	if p.aliases[ref] == "" {
		return ""
	}
	return r.Kind + ":" + p.aliases[ref]
}
func (p *planner) person(ctx context.Context, r collection.Record, m *Match) (resource.Object, []planmodel.NameInput, error) {
	patch := resource.Object{}
	base := resource.Object{}
	if m.Action == ActionExisting {
		base, _ = resource.Clone(m.Snapshot)
	} else {
		gender, known := sourceGender(r)
		if !known {
			p.issue("gender", r.Ref, "unknown sex code retained in bundle; using unknown gender")
		}
		patch["gender"], patch["private"] = gender, r.Private
	}
	for _, id := range r.Identities {
		if err := resource.AddPersonExternalIdentity(base, id.ExternalIdentity); err != nil {
			return nil, nil, err
		}
	}
	attributes := p.appendOwned(base, r.Ref, "attribute", "attribute_list")
	if len(r.Identities) > 0 || attributes {
		patch["attribute_list"] = base["attribute_list"]
	}
	if p.appendOwned(base, r.Ref, "address", "address_list") {
		patch["address_list"] = base["address_list"]
	}
	records := p.s.Names(r.Ref)
	// The primary name comes first; alternates keep their source order.
	slices.SortStableFunc(records, func(a, b *collection.Record) int {
		if a.Name.Primary == b.Name.Primary {
			return 0
		}
		if a.Name.Primary {
			return -1
		}
		return 1
	})
	names := []planmodel.NameInput{}
	for _, n := range records {
		source := n.Name
		surname := map[string]any{"surname": source.Surname, "primary": true}
		if source.SurnamePrefix != "" {
			surname["prefix"] = source.SurnamePrefix
		}
		name := resource.Object{"first_name": source.Given, "surname_list": []any{surname}, "title": source.Title, "suffix": source.Suffix, "nick": source.Nickname, "private": n.Private}
		if source.Type != "" {
			name["type"] = source.Type
		}
		p.ownedEvidence(n.Ref, name)
		if text := source.Note; text != "" && !m.Preserved {
			key := OperationKey(n.Ref) + "_note"
			owned := resource.Object{}
			for _, existing := range append([]resource.Object{m.Snapshot.Obj("primary_name")}, resource.List(m.Snapshot["alternate_names"])...) {
				if resource.NameIdentityEqual(existing, name) {
					owned = existing
					break
				}
			}
			input := resource.Object{"type": "Name Note", "text": resource.Object{"string": text}, "private": n.Private}
			ref, err := p.existingNote(ctx, owned, input)
			if err != nil {
				return nil, nil, err
			}
			if ref != "" {
				p.operations = append(p.operations, planmodel.Operation{Type: "note", Key: key, Ref: ref})
			} else {
				p.operations = append(p.operations, planmodel.Operation{Type: "note", Key: key, Input: input})
			}
			appendHandle(name, "note_list", "$"+key)
		}
		path, err := resource.AppendName(base, name)
		if err != nil {
			return nil, nil, err
		}
		p.namePaths[n.Ref] = "person:" + p.aliases[r.Ref] + "/" + path + ".citation_list"
		names = append(names, planmodel.NameInput{Input: name, Primary: source.Primary})
	}
	if len(names) == 0 && m.Action == ActionCreate {
		names = append(names, planmodel.NameInput{Input: resource.Object{"first_name": r.Label}, Primary: true})
	}
	return patch, names, nil
}

// ownedEvidence references the citations and notes of a record that Gramps
// stores inside its owner, such as a name or attribute.
func (p *planner) ownedEvidence(ref string, object resource.Object) {
	for _, l := range p.s.Outgoing(ref) {
		if p.aliases[l.To] != "" && (l.Kind == "citation" || l.Kind == "note") {
			appendHandle(object, l.Kind+"_list", p.aliases[l.To])
		}
	}
}

// ownedValues converts an owned record's fields. Only the fields its source
// format can express decide whether an existing item is equal.
func (p *planner) ownedValues(kind, owner string, r collection.Record) map[string]string {
	if kind == "address" {
		p.unconverted(r.Ref, "address", owner, r.Address.Unconverted)
		return r.Address.Values()
	}
	return map[string]string{"type": r.Attribute.Type, "value": r.Attribute.Value}
}

// unconverted reports source fields of a typed value that Gramps cannot hold;
// owner names the record the value is converted for, if any.
func (p *planner) unconverted(ref, kind, owner string, lost []collection.Unconverted) {
	of := ""
	if owner != "" {
		of = " of " + owner
	}
	for _, u := range lost {
		p.issue("unconverted", ref, kind+" "+strings.Join(u.Fields, ", ")+of+" retained in bundle; "+u.Reason)
	}
}

// appendOwned appends the owner's converted attributes or addresses to a native
// list. An item equal in every converted field gains only the new evidence. It
// reports whether the owner has any such records.
func (p *planner) appendOwned(base resource.Object, owner, kind, field string) bool {
	items, _ := base[field].([]any)
	found := false
	for _, link := range p.s.Outgoing(owner) {
		r, _ := p.s.Get(link.To)
		if link.Kind != kind || r == nil {
			continue
		}
		found = true
		item := resource.Object{"private": r.Private}
		values := p.ownedValues(kind, owner, *r)
		for key, value := range values {
			item[key] = value
		}
		p.ownedEvidence(r.Ref, item)
		index := slices.IndexFunc(items, func(value any) bool {
			existing, _ := value.(map[string]any)
			for key, want := range values {
				actual := resource.Object(existing).Str(key)
				if key == "type" {
					actual = resource.AttributeType(existing)
				}
				if actual != want {
					return false
				}
			}
			return true
		})
		if index < 0 {
			items = append(items, map[string]any(item))
			continue
		}
		for _, list := range []string{"citation_list", "note_list"} {
			handles, _ := item[list].([]any)
			for _, handle := range handles {
				appendHandle(items[index].(map[string]any), list, handle.(string))
			}
		}
	}
	if found {
		base[field] = items
	}
	return found
}

func appendHandle(object resource.Object, key, handle string) {
	list, _ := object[key].([]any)
	if !slices.ContainsFunc(list, func(v any) bool { return v == handle }) {
		object[key] = append(list, handle)
	}
}
func (p *planner) family(r collection.Record, m *Match) (*planmodel.FamilyInput, error) {
	f := &planmodel.FamilyInput{Children: []resource.Object{}}
	for _, l := range p.s.Outgoing(r.Ref) {
		if !slices.Contains([]string{"father", "mother", "child"}, l.Kind) {
			continue
		}
		alias := p.aliases[l.To]
		if alias == "" {
			p.issue("deferred_family", r.Ref, "omitted endpoint "+l.To+"; membership deferred")
			continue
		}
		target := p.matches[l.To]
		ref := alias
		if l.Kind == "father" || l.Kind == "mother" {
			field := "father_handle"
			if l.Kind == "mother" {
				field = "mother_handle"
			}
			if previous := p.previousSnapshots[r.Ref]; previous != nil && previous.Str(field) != m.Snapshot.Str(field) && !p.correctedParents[r.Ref+"/"+field] {
				continue
			}
			if m.Action == ActionExisting && m.Snapshot.Str(field) != "" && (target.Action != ActionExisting || m.Snapshot.Str(field) != target.Ref) && !p.correctedParents[r.Ref+"/"+field] {
				return nil, fmt.Errorf("existing family has a different %s; review a dedicated family change first", l.Kind)
			}
			if l.Kind == "father" {
				f.Father = &ref
			} else {
				f.Mother = &ref
			}
			continue
		}
		child := resource.Object{"ref": alias, "private": linkPrivate(l)}
		for _, field := range []string{"frel", "mrel"} {
			relation, known := sourceRelation(l, field)
			if !known {
				p.issue("parentage", r.Ref, relation+" preserved as a custom type; verify its meaning")
			}
			child[field] = relation
		}
		if previous := p.previousSnapshots[r.Ref]; previous != nil && target.Action == ActionExisting {
			_, was := nativeLink(previous, "child_ref_list", target.Ref, "")
			_, now := nativeLink(m.Snapshot, "child_ref_list", target.Ref, "")
			if was > 0 && now == 0 {
				continue
			}
		}
		if m.Action == ActionExisting && target.Action == ActionExisting {
			if _, count := nativeLink(m.Snapshot, "child_ref_list", target.Ref, ""); count > 0 {
				continue
			}
		}
		if target.Action == ActionExisting {
			others := slices.DeleteFunc(resource.HandleValues(target.Snapshot, "parent_family_list"), func(handle string) bool { return handle == m.Ref })
			if len(others) > 0 {
				p.issue("parent_family", r.Ref, fmt.Sprintf("existing child %s (%s) would gain another parent family besides %s; verify this parentage", target.Snapshot.Str("gramps_id"), l.To, strings.Join(others, ", ")))
			}
		}
		f.Children = append(f.Children, child)
	}
	return f, nil
}
func fieldValues(r collection.Record, keys ...string) string {
	values := []string{}
	for _, f := range r.Fields {
		if slices.ContainsFunc(keys, func(k string) bool { return strings.EqualFold(k, f.Name) }) && f.Value != "" {
			values = append(values, f.Value)
		}
	}
	return strings.Join(values, "; ")
}
func (p *planner) source(r collection.Record) resource.Object {
	return resource.Object{"title": r.Label, "author": fieldValues(r, "author", "creator"), "pubinfo": fieldValues(r, "publication", "publisher", "publishdate", "pubinfo"), "abbrev": fieldValues(r, "abbreviation"), "private": r.Private}
}

func (p *planner) repositoryRefs(r collection.Record) []resource.Object {
	refs := []resource.Object{}
	for _, link := range p.s.Outgoing(r.Ref) {
		if link.Kind == "repository" && p.aliases[link.To] != "" {
			item := resource.Object{"ref": p.aliases[link.To]}
			if link.Repository != nil {
				item["call_number"], item["media_type"] = link.Repository.CallNumber, link.Repository.MediaType
			}
			if link.Private != nil {
				item["private"] = *link.Private
			}
			refs = append(refs, item)
		}
	}
	return refs
}

func (p *planner) repository(r collection.Record) resource.Object {
	input := resource.Object{"name": r.Label, "type": "Unknown", "private": r.Private}
	if r.Repository != nil && r.Repository.Type != "" {
		input["type"] = r.Repository.Type
	}
	address := resource.Object{}
	if r.Address != nil {
		lost := r.Address.Unconverted
		if r.Repository != nil {
			lost = r.Repository.Unconverted(r.Address)
		}
		p.unconverted(r.Ref, "address", "", lost)
		for field, value := range r.Address.Values() {
			if value != "" {
				address[field] = value
			}
		}
	}
	if len(address) > 0 {
		address["private"] = r.Private
		input["address_list"] = []any{map[string]any(address)}
	}
	urls := []any{}
	if r.Repository != nil {
		for _, url := range r.Repository.URLs {
			urls = append(urls, resource.Object{"path": url.Path, "type": url.Type, "private": r.Private})
		}
	}
	if len(urls) > 0 {
		input["urls"] = urls
	}
	return input
}
func citationPage(r collection.Record) string {
	return fieldValues(r, "page", "pagenumber", "item", "volume", "entry", "record", "detail")
}
func (p *planner) citation(r collection.Record) (resource.Object, error) {
	input := resource.Object{"page": citationPage(r), "private": r.Private}
	if confidence := r.Citation.Confidence; confidence != nil {
		input["confidence"] = *confidence
	}
	if r.Date != nil {
		date, reason, err := convertDate(r.Date)
		if err != nil {
			return nil, err
		}
		if reason != "" {
			p.issue("date", r.Ref, reason)
		}
		input["date"] = map[string]any(date)
	}
	for _, l := range p.s.Outgoing(r.Ref) {
		if l.Kind == "source" {
			input["source_handle"] = p.aliases[l.To]
		}
	}
	if input["source_handle"] == "" || input["source_handle"] == nil {
		p.issue("citation_source", r.Ref, "citation source omitted; explicit review required")
	}
	return input, nil
}
func (p *planner) event(r collection.Record) (resource.Object, error) {
	d, reason, err := convertDate(r.Date)
	if reason != "" {
		p.issue("date", r.Ref, reason)
	}
	event := resource.Object{"type": r.Label, "description": r.Event.Description, "date": d, "private": r.Private}
	p.appendOwned(event, r.Ref, "attribute", "attribute_list")
	for _, l := range p.s.Outgoing(r.Ref) {
		if l.Kind == "place" && p.aliases[l.To] != "" {
			event["place"] = p.aliases[l.To]
		}
		if l.Kind == "site" {
			p.issue("event_site", r.Ref, "second site retained in bundle; not flattened onto the event place")
		}
	}
	return event, err
}

// existingEvent keeps a reused event's facts and appends only its incoming attributes.
func (p *planner) existingEvent(r collection.Record, m *Match) (resource.Object, error) {
	base, err := resource.Clone(m.Snapshot)
	if err != nil || !p.appendOwned(base, r.Ref, "attribute", "attribute_list") {
		return resource.Object{}, err
	}
	return resource.Object{"attribute_list": base["attribute_list"]}, nil
}
func (p *planner) mediaFile(ctx context.Context, r collection.Record) (collection.MediaFile, string, error) {
	m, ok := p.s.MediaFile(r.Ref)
	if !ok {
		return collection.MediaFile{}, "", fmt.Errorf("missing original media manifest")
	}
	if m.Path == "" || m.SHA256 == "" {
		return m, "", fmt.Errorf("original media is %s; re-extract with a complete --media-root or explicitly omit this record", m.Status)
	}
	root := p.b.MediaRoot
	if p.options.MediaRoot != "" {
		root = p.options.MediaRoot
	}
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return m, "", err
	}
	name := filepath.FromSlash(m.Path)
	if !filepath.IsLocal(name) {
		return m, "", fmt.Errorf("media path escapes media root")
	}
	file := filepath.Join(root, name)
	actual, err := filepath.EvalSymlinks(file)
	if err != nil {
		return m, "", err
	}
	rel, err := filepath.Rel(root, actual)
	if err != nil || !filepath.IsLocal(rel) {
		return m, "", fmt.Errorf("media path escapes media root")
	}
	original, err := resource.InspectMedia(ctx, actual, nil)
	if err != nil {
		return m, "", err
	}
	if original.Bytes != m.Bytes || original.SHA256 != m.SHA256 {
		return m, "", fmt.Errorf("original media changed after extraction")
	}
	return m, actual, nil
}
func (p *planner) media(ctx context.Context, r collection.Record) (resource.Object, *planmodel.UploadInput, error) {
	m, file, err := p.mediaFile(ctx, r)
	if err != nil {
		return nil, nil, err
	}
	date, reason, err := convertDate(r.Date)
	if reason != "" {
		p.issue("date", r.Ref, reason)
	}
	if err != nil {
		return nil, nil, err
	}
	attrs := []any{map[string]any{"type": resource.OriginalFilenameAttribute, "value": r.Media.File}}
	input := resource.Object{"desc": r.Label, "date": date, "private": r.Private, "attribute_list": attrs}
	return input, &planmodel.UploadInput{File: file, MIME: m.MIME, SHA256: m.SHA256, Bytes: m.Bytes}, nil
}
func (p *planner) verifyExistingMedia(ctx context.Context, r collection.Record, m *Match) error {
	original, _, err := p.mediaFile(ctx, r)
	if err != nil {
		return err
	}
	_, err = resource.VerifyMediaDigest(ctx, p.client, m.Ref, fileinput.FileDigest{Bytes: original.Bytes, SHA256: original.SHA256})
	if err != nil {
		return fmt.Errorf("cannot reuse media %s as %s: %w; reuse never replaces original bytes; inspect import diff/prepare --dry-run and choose create (clear ref/snapshot) for a reviewed new original, or resolve the original-file mismatch", r.Ref, m.Ref, err)
	}
	return nil
}
func (p *planner) recordNotes(ctx context.Context, r collection.Record) error {
	if r.Kind == "note" {
		return nil
	}
	match := p.matches[r.Ref]
	if match != nil && match.Preserved {
		return nil
	} // a verified prior import already preserved these notes
	if p.reusedShared(r) {
		return nil
	}
	if err := p.reusedEventDetails(ctx, r, match); err != nil {
		return err
	}
	text := incomingLabelEvidence(r, match)
	text = append(text, literalRecordEvidence(r, match)...)
	if len(text) == 0 {
		return nil
	}
	input := resource.Object{"type": "General", "text": resource.Object{"string": strings.Join(text, "\n\n")}, "private": r.Private || match != nil && match.Snapshot["private"] == true}
	return p.addOwnedNote(ctx, r.Ref, OperationKey(r.Ref)+"_evidence", input)
}

// The original date text is evidence only when the native date cannot hold it:
// the conversion is lossy, or a reused record keeps a different date.
func dateLost(r collection.Record, match *Match) bool {
	date, reason, err := convertDate(r.Date)
	if reason != "" || err != nil {
		return true
	}
	return match != nil && match.Action == ActionExisting && dates.DateText(date) != dates.DateText(match.Snapshot.Obj("date"))
}

// Derived notes are additive, but identical content on the same owner is one
// verified attachment. Both repeated source links and later exports use this
// path, so identity reuse never silently suppresses newly supplied evidence.
func (p *planner) addOwnedNote(ctx context.Context, source, key string, input resource.Object) error {
	digest, err := planmodel.Hash(input)
	if err != nil {
		return err
	}
	subject := p.subject(source)
	identity := subject + "/" + digest
	if p.notes[identity] {
		return nil
	}
	if key == "" {
		key = OperationKey(source) + "_note_" + digest
	}
	var owned resource.Object
	if match := p.matches[source]; match != nil {
		owned = match.Snapshot
	}
	ref, err := p.existingNote(ctx, owned, input)
	if err != nil {
		return err
	}
	op := planmodel.Operation{Type: "note", Key: key, Input: input, To: []string{subject}}
	if ref != "" {
		op.Ref = ref
		op.Input = nil
	}
	p.operations = append(p.operations, op)
	p.notes[identity] = true
	return nil
}
func (p *planner) attach(ctx context.Context, l collection.Link) error {
	target := p.aliases[l.To]
	subject := p.subject(l.From)
	r, _ := p.s.Get(l.To)
	owner, _ := p.s.Get(l.From)
	if owner == nil || r == nil {
		return fmt.Errorf("invalid bundle link")
	}
	if slices.Contains([]string{"name", "attribute", "father", "mother", "child", "place", "parent_place", "source", "site"}, l.Kind) {
		return nil
	}
	if owner.Kind == "attribute" || owner.Kind == "association" {
		// Their owners' writes reference these citations, notes and people.
		if !slices.Contains([]string{"citation", "note", "associate"}, l.Kind) {
			p.issue(owner.Kind+"_owner", l.To, l.Kind+" owned by a Gramps "+owner.Kind+" has no native attachment; retained in bundle")
		}
		return nil
	}
	if l.Kind == "template" {
		if subject == "" {
			return nil
		}
		return p.attachTemplate(ctx, l, *owner, *r)
	}
	if subject == "" {
		return nil
	}
	if l.Kind == "address" {
		// Person writes convert their addresses; no other Gramps record has any.
		if owner.Kind != "person" {
			p.issue("address_owner", l.To, owner.Kind+"-owned address retained in bundle; Gramps "+owner.Kind+" records have no addresses")
		}
		return nil
	}
	if l.Kind == "url" {
		return p.attachURL(ctx, l, *owner, *r)
	}
	if l.Kind == "association" {
		p.associate(*owner, *r)
		return nil
	}
	if target == "" {
		p.issue("omitted_link", l.To, "supporting record omitted from "+l.From)
		return nil
	}
	switch l.Kind {
	case "repository":
		return p.attachRepository(ctx, l, *owner, *r)
	case "citation":
		return p.attachCitation(ctx, l, *owner, *r, target, subject)
	case "event":
		p.attachEvent(l, *owner, *r, target, subject)
	case "media":
		p.attachMedia(l, *owner, target, subject)
	case "note":
		p.attachNote(l, *owner, target, subject)
	default:
		p.issue("unsupported_link", l.To, "unsupported "+l.Kind+" ownership from "+l.From+" retained in bundle")
	}
	return nil
}

// associate appends a Gramps person reference after every person exists, so
// mutual associations never form a creation cycle.
func (p *planner) associate(owner, association collection.Record) {
	for _, link := range p.s.Outgoing(association.Ref) {
		if link.Kind != "associate" {
			continue
		}
		if p.aliases[link.To] == "" {
			p.issue("omitted_link", link.To, "associated person omitted from "+owner.Ref)
			continue
		}
		ref := resource.Object{"ref": p.aliases[link.To], "rel": association.Association.Relationship, "private": association.Private}
		p.ownedEvidence(association.Ref, ref)
		p.operations = append(p.operations, planmodel.Operation{Type: "person", Ref: p.aliases[owner.Ref], PersonRefs: []resource.Object{ref}})
	}
}

// BindGuards closes the interval between conversion reads and the reconciliation
// planner's reads, returning the guards the plan lacks. Reads used only to rule
// out reuse are guarded too, so intervening edits cannot turn stale copied values
// into intentional patches.
func (p Prepared) BindGuards(ctx context.Context, client *gramps.Client, plan planmodel.Reconciliation) ([]resource.RecordSnapshot, error) {
	originals := map[string]resource.Object{}
	for _, step := range plan.Steps {
		if step.Before != nil {
			originals[step.Type.Name+"/"+step.Before.Str("handle")] = step.Before
		}
	}
	for _, guard := range plan.Guards {
		originals[guard.Type.Name+"/"+guard.Record.Str("handle")] = guard.Record
	}
	additional := []resource.RecordSnapshot{}
	groups := map[planmodel.Kind][]string{}
	for _, guard := range p.Guards {
		kind := guard.Type
		if _, exists := originals[kind.Name+"/"+guard.Record.Str("handle")]; !exists {
			groups[planmodel.Kind(kind.Singular)] = append(groups[planmodel.Kind(kind.Singular)], guard.Record.Str("handle"))
		}
	}
	fresh, err := readImportTargets(ctx, client, groups)
	if err != nil {
		return nil, err
	}
	for _, guard := range p.Guards {
		kind := guard.Type
		key := kind.Name + "/" + guard.Record.Str("handle")
		found, exists := originals[key]
		if !exists {
			found = fresh[kind.Singular+"/"+guard.Record.Str("handle")]
			if found == nil {
				return nil, fmt.Errorf("verify conversion read %s: record is missing", key)
			}
			additional = append(additional, resource.RecordSnapshot{Type: kind, Record: found})
			originals[key] = found
		}
		if !sameSnapshot(guard.Record, found) {
			return nil, fault.Conflict(fmt.Errorf("mapped %s %s changed during preparation; retry", kind.Singular, guard.Record.Str("handle")))
		}
	}
	return additional, nil
}

// Identical literal content on this owner is verified without changing existing
// styles or a more restrictive privacy setting. The note already preserves the
// source evidence, even when its presentation was edited outside the import.
// An existing note already attached to this mapped owner is verified
// in place. This preserves updated person notes without duplicating unchanged
// transcriptions when another field changes on a later export.
func (p *planner) existingNote(ctx context.Context, owner, input resource.Object) (string, error) {
	refs, _ := owner["note_list"].([]any)
	for _, value := range refs {
		handle, ok := value.(string)
		if !ok {
			continue
		}
		note, err := p.lookup.ByHandle(ctx, resource.Notes, handle)
		if err != nil {
			return "", err
		}
		if note.Str("type") == input.Str("type") && note.Obj("text").Str("string") == input["text"].(resource.Object).Str("string") && (input["private"] != true || note["private"] == true) {
			return handle, nil
		}
	}
	return "", nil
}
