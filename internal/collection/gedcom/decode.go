package gedcom

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/identity"
)

type decoder struct {
	b                        *collection.Builder
	refs                     map[string][]string
	declared                 map[*node][]string
	nodes                    map[string]*node
	places                   map[string]string
	placeCoordinateConflicts map[string]bool
	counter                  int
}

func (d *decoder) skipVoidPointer(n *node, owner string) bool {
	if !n.voidPointer() {
		return false
	}
	n.reference()
	if len(n.Children) != 0 {
		d.b.Warn("null_pointer_details", "", owner, fmt.Sprintf("GEDCOM %s @VOID@ on line %d has details retained in native subtree; review unconverted evidence", n.Tag, n.Line))
	}
	return true
}
func native(n *node) collection.Row {
	data, _ := json.Marshal(collection.GEDCOMRange{FirstLine: n.Line, LastLine: n.endLine})
	return collection.Row{"GEDCOM": string(data)}
}

// add records the structure n as r, which carries its kind, label and typed
// facts; Raw keeps n's line range. A record without a structure of its own
// (n is nil) keeps no range.
func (d *decoder) add(r collection.Record, id string, n *node) string {
	if id == "" {
		d.counter++
		id = "inline-" + strconv.Itoa(d.counter)
	}
	r.Ref, r.Raw = r.Kind+":"+id, collection.Row{}
	if n != nil {
		r.Raw = native(n)
		n.used, n.owner = true, r.Ref
	}
	return d.b.Add(r)
}

func (d *decoder) declare(n *node) {
	if kind := mappings.RecordKinds[n.Tag]; kind != "" && kind != "media" {
		label := n.value("NAME")
		if n.Tag == "SOUR" {
			label = n.value("TITL")
		}
		d.declared[n] = []string{d.add(collection.Record{Kind: kind, Label: label}, n.XRef, n)}
	}
	if n.Tag == "OBJE" {
		d.declared[n] = d.media(n, n.XRef)
	}
	if n.XRef != "" {
		d.refs[n.XRef] = d.declared[n]
	}
}

// targets resolves a pointer to the records its target declared. A pointer to
// a record of another kind is reported and not linked, so a note never becomes
// a father. An undeclared pointer keeps the expected kind and is reported as a
// missing reference when the snapshot is indexed.
func (d *decoder) targets(n *node, owner, kind string) []string {
	xref := n.reference()
	declared := d.nodes[xref]
	if declared == nil {
		return []string{kind + ":" + xref}
	}
	if mappings.RecordKinds[declared.Tag] != kind {
		d.b.Warn("pointer_type", "", owner, fmt.Sprintf("GEDCOM %s on line %d points to %s record %s, not a %s record; link skipped and retained in native lines", n.Tag, n.Line, declared.Tag, xref, kind))
		return nil
	}
	return d.refs[xref]
}
func (d *decoder) decode(n *node) {
	if n.Tag == "HEAD" || n.Tag == "TRLR" || n.Tag == "SUBM" {
		return
	}
	refs := d.declared[n]
	if len(refs) == 0 {
		return
	}
	ref := refs[0]
	switch n.Tag {
	case "INDI":
		d.person(n, ref)
	case "FAM":
		d.family(n, ref)
	case "SOUR":
		d.source(n, ref)
	case "NOTE", "SNOTE":
		d.b.Update(ref, func(r *collection.Record) { r.Note, r.Private = &collection.Note{Text: n.text()}, privacy(n) })
		d.evidence(n, ref)
	case "REPO":
		d.b.Update(ref, func(r *collection.Record) { r.Private = privacy(n) })
		d.evidence(n, ref)
	case "OBJE":
		d.mediaEvidence(n, refs)
	}
}

func (d *decoder) person(n *node, ref string) {
	gender := "unknown"
	switch n.value("SEX") {
	case "M":
		gender = "male"
	case "F":
		gender = "female"
	case "U", "":
	default:
		d.b.Warn("gender", "", ref, "unsupported GEDCOM SEX retained; using unknown")
	}
	identities := d.identities(n, ref)
	d.b.Update(ref, func(r *collection.Record) {
		r.Identities = append(r.Identities, identities...)
		r.Person, r.Private = &collection.Person{Gender: gender}, privacy(n)
	})
	for i, name := range n.children("NAME") {
		d.name(name, ref, i == 0, "")
	}
	for _, child := range n.Children {
		if d.b.Err() != nil {
			return
		}
		switch child.Tag {
		case "ALIA":
			// Gramps reads a pointer as an Alias association and text as an alternate name.
			if d.skipVoidPointer(child, ref) {
				continue
			}
			if child.pointer() {
				d.association(child, ref, func() string { return "Alias" })
			} else {
				d.name(child, ref, false, "Also Known As")
			}
		case "ASSO":
			if !d.skipVoidPointer(child, ref) && child.pointer() {
				d.association(child, ref, func() string { return d.role(child, ref) })
			}
		case "ADDR":
			typed := address(child)
			to := d.add(collection.Record{Kind: "address", Label: addressText(typed), Address: typed}, "", child)
			d.b.Link(collection.Link{From: ref, To: to, Kind: "address"})
		default:
			if kind := mappings.AttributeTypes[child.Tag]; kind != "" {
				d.evidence(child, d.attribute(ref, kind, child, child.text()))
			}
		}
	}
	d.events(n, ref)
	d.evidence(n, ref)
}

// identities reads FamilySearch person identifiers from _FSFTID and, in
// GEDCOM 7, from EXID with a registered FamilySearch authority.
func (d *decoder) identities(n *node, ref string) []collection.Identity {
	identities := []collection.Identity{}
	for _, identifier := range n.children("_FSFTID") {
		id, err := identity.ParseExternalIdentity("familysearch", identifier.text())
		if err != nil {
			d.b.Warn("unknown_identity", "", ref, err.Error())
			continue
		}
		identities = append(identities, collection.Identity{ExternalIdentity: id, Raw: native(identifier)})
	}
	for _, identifier := range n.children("EXID") {
		authority, value := identifier.value("TYPE"), identifier.text()
		// The registered FamilySearch authority names public Family Tree PIDs.
		// URL prefixes are also permitted by GEDCOM 7's EXID.TYPE convention.
		// https://github.com/FamilySearch/GEDCOM-registries/blob/main/uri/exid-types/FamilySearch-PersonId.yaml
		supported := authority == "https://gedcom.io/exid-type/FamilySearch-PersonId" || authority == "https://www.familysearch.org/tree/person/details/" || authority == "https://www.familysearch.org/tree/person/"
		if n.major != 7 || len(identifier.children("TYPE")) != 1 || !supported {
			d.b.Warn("unknown_identity", "", ref, "GEDCOM EXID authority is unsupported or missing; retained in native subtree")
			continue
		}
		id, err := identity.ParseExternalIdentity("familysearch", value)
		if err != nil {
			d.b.Warn("unknown_identity", "", ref, err.Error())
			continue
		}
		identities = append(identities, collection.Identity{ExternalIdentity: id, Raw: native(identifier)})
	}
	return identities
}

func (d *decoder) family(n *node, ref string) {
	d.b.Update(ref, func(r *collection.Record) { r.Private = privacy(n) })
	for _, member := range []struct{ tag, kind string }{{"HUSB", "father"}, {"WIFE", "mother"}} {
		for _, child := range n.children(member.tag) {
			if d.skipVoidPointer(child, ref) {
				continue
			}
			people := d.targets(child, ref, "person")
			if person := d.nodes[child.Value]; person != nil && len(people) != 0 {
				for _, family := range person.children("FAMS") {
					if family.Value == n.XRef {
						family.reference()
					}
				}
			}
			for _, person := range people {
				d.b.Link(collection.Link{From: ref, To: person, Kind: member.kind})
			}
		}
	}
	for _, child := range n.children("CHIL") {
		if d.skipVoidPointer(child, ref) {
			continue
		}
		for _, person := range d.targets(child, ref, "person") {
			d.b.Link(collection.Link{From: ref, To: person, Kind: "child", Child: d.childRelationships(child, d.nodes[child.Value], n, ref)})
		}
	}
	d.events(n, ref)
	d.evidence(n, ref)
}

func (d *decoder) source(n *node, ref string) {
	d.b.Update(ref, func(r *collection.Record) {
		r.Label, r.Private = n.value("TITL"), privacy(n)
		r.Fields = []collection.Field{{Name: "Author", Value: n.value("AUTH")}, {Name: "Publication", Value: n.value("PUBL")}, {Name: "Abbreviation", Value: n.value("ABBR")}}
		r.Evidence = actualText(n.value("TEXT"))
	})
	d.evidence(n, ref)
	for _, repo := range n.children("REPO") {
		if d.skipVoidPointer(repo, ref) {
			continue
		}
		for _, repository := range d.targets(repo, ref, "repository") {
			d.b.Link(collection.Link{From: ref, To: repository, Kind: "repository", Repository: &collection.RepositoryLink{CallNumber: repo.value("CALN"), MediaType: repo.child("CALN").value("MEDI")}})
		}
	}
}

func (d *decoder) events(n *node, owner string) {
	primary := map[string]bool{}
	for _, child := range n.Children {
		if d.b.Err() != nil {
			return
		}
		label, ok := mappings.EventTypes[child.Tag]
		if !ok {
			continue
		}
		if label == "Custom" && child.value("TYPE") != "" {
			label = child.value("TYPE")
		}
		preferred := false
		if (child.Tag == "BIRT" || child.Tag == "DEAT") && !primary[child.Tag] {
			primary[child.Tag] = true
			preferred = true
		}
		// A bare Y asserts that the event happened; it is no description.
		description := child.text()
		if description == "Y" {
			description = ""
		}
		ref := d.add(collection.Record{Kind: "event", Label: label, Private: privacy(child), Event: &collection.Event{Description: description}}, "", child)
		date := d.date(child.child("DATE"), ref)
		d.b.Update(ref, func(r *collection.Record) { r.Date = date })
		role := "Primary"
		if strings.HasPrefix(owner, "family:") {
			role = "Family"
		}
		d.b.Link(collection.Link{From: owner, To: ref, Kind: "event", Event: &collection.EventLink{Role: role, Preferred: preferred}})
		for _, partner := range []*node{child.child("HUSB"), child.child("WIFE")} {
			if partner.child("AGE") != nil {
				partner.used = true
			}
		}
		for _, attribute := range []struct {
			n    *node
			kind string
		}{{child.child("AGE"), "Age"}, {child.child("HUSB").child("AGE"), "Father's Age"}, {child.child("WIFE").child("AGE"), "Mother's Age"}, {child.child("CAUS"), "Cause"}, {child.child("ADDR"), "Address"}} {
			if attribute.n == nil {
				continue
			}
			if attribute.kind == "Address" {
				d.attribute(ref, attribute.kind, attribute.n, addressText(address(attribute.n)))
			} else {
				d.attribute(ref, attribute.kind, attribute.n, attribute.n.text())
			}
		}
		// An associated person takes part in the event with its role, as a Gramps witness does.
		for _, association := range child.children("ASSO") {
			if !d.skipVoidPointer(association, ref) && association.pointer() {
				for _, person := range d.targets(association, ref, "person") {
					d.b.Link(collection.Link{From: person, To: ref, Kind: "event", Event: &collection.EventLink{Role: d.role(association, ref)}})
				}
			}
		}
		if place := child.child("PLAC"); place != nil {
			placeRef := d.place(place)
			if placeRef != "" {
				d.b.Link(collection.Link{From: ref, To: placeRef, Kind: "place"})
				d.evidence(place, placeRef)
			}
		}
		d.evidence(child, ref)
	}
}
func (d *decoder) name(n *node, owner string, primary bool, kind string) {
	parts := strings.Split(n.text(), "/")
	given, surname, suffix := strings.TrimSpace(parts[0]), "", ""
	if len(parts) > 1 {
		surname = strings.TrimSpace(parts[1])
	}
	if len(parts) > 2 {
		suffix = strings.TrimSpace(strings.Join(parts[2:], "/"))
	}
	if explicit := n.value("GIVN"); explicit != "" {
		given = explicit
	}
	prefix := n.value("SPFX")
	if explicit := n.value("SURN"); explicit != "" {
		surname = explicit
	} else if prefix != "" {
		// The slashed surname includes its prefix; Gramps stores it separately.
		surname = strings.TrimSpace(strings.TrimPrefix(surname, prefix+" "))
	}
	if explicit := n.value("NSFX"); explicit != "" {
		suffix = explicit
	}
	if explicit := n.value("TYPE"); explicit != "" {
		kind = nameType(explicit)
	}
	typed := &collection.Name{Given: given, Surname: surname, SurnamePrefix: prefix, Title: n.value("NPFX"), Suffix: suffix, Nickname: n.value("NICK"), Type: kind, Primary: primary}
	ref := d.add(collection.Record{Kind: "name", Label: collection.NameLabel(typed), Private: privacy(n), Name: typed}, "", n)
	d.b.Link(collection.Link{From: owner, To: ref, Kind: "name"})
	d.evidence(n, ref)
}

// association is a Gramps person reference. It owns its evidence and points
// to the associated person. A pointer to another kind of record converts no
// association, so its role is read only for a person.
func (d *decoder) association(n *node, owner string, relationship func() string) {
	people := d.targets(n, owner, "person")
	if len(people) == 0 {
		return
	}
	role := relationship()
	ref := d.add(collection.Record{Kind: "association", Label: role, Private: privacy(n), Association: &collection.Association{Relationship: role}}, "", n)
	d.b.Link(collection.Link{From: owner, To: ref, Kind: "association"})
	d.b.Link(collection.Link{From: ref, To: people[0], Kind: "associate"})
	d.evidence(n, ref)
}

func (d *decoder) role(n *node, owner string) string {
	role := n.child("ROLE")
	if role == nil {
		role = n.child(mappings.LegacyAssociationTag)
	}
	value := role.text()
	if phrase := role.value("PHRASE"); phrase != "" {
		return phrase
	}
	if mapped := mappings.Roles[value]; mapped != "" {
		return mapped
	}
	if value == "" {
		d.b.Warn("association", "", owner, fmt.Sprintf("GEDCOM %s on line %d has no role; using Unknown pending review", n.Tag, n.Line))
		return "Unknown"
	}
	return value
}

func (d *decoder) attribute(owner, kind string, n *node, value string) string {
	ref := d.add(collection.Record{Kind: "attribute", Label: kind, Private: privacy(n), Attribute: &collection.Attribute{Type: kind, Value: value}}, "", n)
	d.b.Link(collection.Link{From: owner, To: ref, Kind: "attribute"})
	return ref
}

// address maps a GEDCOM address to Gramps address fields; GEDCOM has no
// phone field in an address. Without ADR1-3 lines, the free-form text becomes
// the street. Otherwise the text is converted only when it repeats the
// structured parts, and stays unconverted for review.
func address(n *node) *collection.Address {
	lines := []string{}
	for _, tag := range []string{"ADR1", "ADR2", "ADR3", "CITY", "STAE", "POST", "CTRY"} {
		lines = append(lines, n.value(tag))
	}
	street, locality := lines[0], strings.Join(slices.DeleteFunc(slices.Clone(lines[1:3]), func(line string) bool { return line == "" }), ", ")
	text := n.text()
	if lines[0]+lines[1]+lines[2] == "" {
		street = strings.ReplaceAll(text, "\n", ", ")
	} else {
		for _, line := range lines {
			if line != "" {
				text = strings.ReplaceAll(text, line, "")
			}
		}
		if strings.IndexFunc(text, func(r rune) bool { return !unicode.IsSpace(r) && !unicode.IsPunct(r) }) >= 0 {
			n.valueUsed = false
		}
	}
	return &collection.Address{Street: &street, Locality: &locality, City: &lines[3], State: &lines[4], Postal: &lines[5], Country: &lines[6]}
}

// addressText joins an address's non-empty fields for its record label.
func addressText(a *collection.Address) string {
	parts := []string{}
	for _, value := range []*string{a.Street, a.Locality, a.City, a.State, a.Postal, a.Country} {
		if value != nil && *value != "" {
			parts = append(parts, *value)
		}
	}
	return strings.Join(parts, ", ")
}

func (d *decoder) evidence(n *node, owner string) { d.evidenceIn(n.Children, owner) }

// mediaEvidence links the multimedia's evidence to the media record of every
// FILE. Each structure is decoded once, so sibling files share one note,
// citation or nested media record rather than multiplying them.
func (d *decoder) mediaEvidence(n *node, refs []string) {
	children := slices.DeleteFunc(slices.Clone(n.Children), func(child *node) bool { return !evidenceTags[child.Tag] })
	d.evidenceIn(children, refs...)
}

var evidenceTags = map[string]bool{"NOTE": true, "SNOTE": true, "SOUR": true, "OBJE": true, "WWW": true, "_URL": true}

// evidenceIn decodes evidence structures once and links each to every owner.
// The first owner receives diagnostics.
func (d *decoder) evidenceIn(children []*node, owners ...string) {
	owner := owners[0]
	for _, child := range children {
		if d.b.Err() != nil {
			return
		}
		switch child.Tag {
		case "NOTE", "SNOTE":
			if d.skipVoidPointer(child, owner) {
				continue
			}
			var notes []string
			if child.pointer() {
				notes = d.targets(child, owner, "note")
			} else {
				notes = append(notes, d.add(collection.Record{Kind: "note", Private: privacy(child), Note: &collection.Note{Text: child.text()}}, "", child))
			}
			d.linkEach(owners, notes, "note")
		case "SOUR":
			if d.skipVoidPointer(child, owner) {
				continue
			}
			d.citation(child, owners)
		case "OBJE":
			if d.skipVoidPointer(child, owner) {
				continue
			}
			var refs []string
			if child.pointer() {
				refs = d.targets(child, owner, "media")
			} else {
				refs = d.media(child, "")
				d.mediaEvidence(child, refs)
			}
			d.linkEach(owners, refs, "media")
		case "WWW", "_URL":
			ref := d.add(collection.Record{Kind: "url", Label: child.value("TITL"), URL: &collection.URL{Path: child.text()}}, "", child)
			d.linkEach(owners, []string{ref}, "url")
		}
	}
}

// linkEach links every owner to every target.
func (d *decoder) linkEach(owners, targets []string, kind string) {
	for _, from := range owners {
		for _, to := range targets {
			if d.b.Err() != nil {
				return
			}
			d.b.Link(collection.Link{From: from, To: to, Kind: kind})
		}
	}
}

// citation decodes a source citation cited by every owner, then its own
// evidence. A citation of no source record is not converted.
func (d *decoder) citation(child *node, owners []string) {
	owner := owners[0]
	var sources []string
	if child.pointer() {
		sources = d.targets(child, owner, "source")
	} else {
		sources = append(sources, d.add(collection.Record{Kind: "source", Label: child.text()}, "", child))
	}
	if len(sources) == 0 {
		return
	}
	source := sources[0]
	// Citation NOTE children become linked notes through evidence below.
	typed := &collection.Citation{}
	// Gramps's GEDCOM importer and exporter pair QUAY 0-3 with these confidence levels.
	if quality := child.child("QUAY"); quality != nil {
		if level, ok := map[string]int64{"0": 0, "1": 1, "2": 3, "3": 4}[quality.text()]; ok {
			typed.Confidence = &level
		} else {
			quality.valueUsed = false
		}
	}
	page := child.value("PAGE")
	ref := d.add(collection.Record{Kind: "citation", Label: page, Private: privacy(child), Citation: typed, Fields: []collection.Field{{Name: "Page", Value: page}}, Evidence: actualText(child.child("DATA").value("TEXT"))}, "", child)
	if data := child.child("DATA"); data != nil {
		date := d.date(data.child("DATE"), ref)
		d.b.Update(ref, func(r *collection.Record) { r.Date = date })
		if data.child("TEXT") != nil || data.child("DATE") != nil {
			data.used = true
		}
	}
	d.b.Link(collection.Link{From: ref, To: source, Kind: "source"})
	d.linkEach(owners, []string{ref}, "citation")
	d.evidence(child, ref)
}

func (d *decoder) media(n *node, id string) []string {
	refs := []string{}
	files, shared := n.children("FILE"), n.value("TITL")
	for i, file := range files {
		if d.b.Err() != nil {
			return refs
		}
		key := id
		if len(files) > 1 {
			key += ":" + strconv.Itoa(i+1)
		}
		if id == "" {
			key = ""
		}
		title := file.value("TITL")
		if title == "" {
			title = shared
		}
		ref := d.add(collection.Record{Kind: "media", Label: title, Private: privacy(n), Media: &collection.Media{File: file.text()}}, key, n)
		refs = append(refs, ref)
	}
	if len(files) == 0 {
		ref := d.add(collection.Record{Kind: "media", Label: n.value("TITL"), Private: privacy(n), Media: &collection.Media{}}, id, n)
		refs = append(refs, ref)
		d.b.Warn("media_missing_file", "", ref, "GEDCOM multimedia has no original FILE")
	}
	return refs
}

// privacy accepts GEDCOM 5.5 lowercase values and GEDCOM 7 enumeration lists
// such as "CONFIDENTIAL, LOCKED".
func privacy(n *node) bool {
	if n.privacyRead {
		return n.privacyValue
	}
	// Reused media owners parse their shared privacy text only once.
	n.privacyRead = true
	private, complete := false, true
	for value := range strings.SplitSeq(n.value("RESN"), ",") {
		value = strings.TrimSpace(value)
		if strings.EqualFold(value, "privacy") || strings.EqualFold(value, "confidential") {
			private = true
		} else if value != "" {
			complete = false
		}
	}
	if !complete {
		n.child("RESN").valueUsed = false
	}
	n.privacyValue = private
	return private
}

// actualText keeps a GEDCOM TEXT transcription as evidence.
func actualText(text string) []collection.EvidenceText {
	if text == "" {
		return nil
	}
	return []collection.EvidenceText{{Label: "ActualText", Text: text}}
}
