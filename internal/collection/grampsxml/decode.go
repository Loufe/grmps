package grampsxml

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/identity"
)

type decoder struct {
	b         *collection.Builder
	counts    map[string]int // owned records numbered per owner and kind
	skipped   map[string]int
	textLimit int64
	elements  int // elements read for the object being decoded
}

// object tracks native content of one primary object that the shared import
// model does not convert. It stays in the record's GrampsXML element.
type object struct {
	ref, handle string
	lost        map[string]bool
}

func (o *object) lose(path string) { o.lost[path] = true }

// attrs reports native attributes beyond the known ones.
func (o *object) attrs(n *node, prefix string, known ...string) {
	for key := range n.Attrs {
		if !slices.Contains(known, key) {
			o.lose(prefix + "@" + key)
		}
	}
}

var sections = map[string]struct{ element, kind string }{
	"events": {"event", "event"}, "people": {"person", "person"}, "families": {"family", "family"},
	"citations": {"citation", "citation"}, "sources": {"source", "source"}, "places": {"placeobj", "place"},
	"objects": {"object", "media"}, "repositories": {"repository", "repository"}, "notes": {"note", "note"},
}

func encode(n *node) string {
	data, _ := json.Marshal(n)
	return string(data)
}

func private(n *node) bool { return n.attr("priv") == "1" }

// native keeps an element as a record's or reference's only Raw value.
func native(n *node) collection.Row { return collection.Row{"GrampsXML": encode(n)} }

// add records the element n as r, which carries its reference, kind and typed
// facts.
func (d *decoder) add(r collection.Record, n *node) {
	r.Raw, r.Private = native(n), private(n)
	d.b.Add(r)
}

// nativeRef retains a reference's native element and its privacy.
func nativeRef(l collection.Link, n *node) collection.Link {
	privacy := private(n)
	l.Raw, l.Private = native(n), &privacy
	return l
}

func (d *decoder) object(section string, n *node) error {
	spec, ok := sections[section]
	if !ok || n.Tag != spec.element {
		// Tags, bookmarks and name maps have no collection record.
		return d.skipObject(section + "/" + n.Tag)
	}
	handle := n.attr("handle")
	if handle == "" {
		return fmt.Errorf("gramps XML %s %q has no handle", n.Tag, n.attr("id"))
	}
	o := &object{ref: spec.kind + ":" + handle, handle: handle, lost: map[string]bool{}}
	o.attrs(n, "", append([]string{"handle", "id", "change", "priv"}, map[string][]string{"note": {"type", "format"}, "place": {"type"}}[spec.kind]...)...)
	// Each kind adds its record with the typed facts its element states
	// directly, before its children add owned records.
	switch spec.kind {
	case "person":
		d.person(o, n)
	case "family":
		d.family(o, n)
	case "event":
		d.event(o, n)
	case "place":
		d.place(o, n)
	case "source":
		d.add(collection.Record{Ref: o.ref, Kind: "source", Label: n.text("stitle"),
			Fields: []collection.Field{{Name: "Author", Value: n.text("sauthor")}, {Name: "Publication", Value: n.text("spubinfo")}, {Name: "Abbreviation", Value: n.text("sabbrev")}}}, n)
		for _, child := range n.Children {
			switch child.Tag {
			case "stitle", "sauthor", "spubinfo", "sabbrev":
			case "reporef":
				d.b.Link(nativeRef(collection.Link{From: o.ref, To: "repository:" + child.attr("hlink"), Kind: "repository",
					Repository: &collection.RepositoryLink{CallNumber: child.attr("callno"), MediaType: child.attr("medium")}}, child))
				for _, nested := range child.Children {
					o.lose("reporef/" + nested.Tag)
				}
			default:
				d.reference(o, o.ref, "", child)
			}
		}
	case "citation":
		d.citation(o, n)
	case "media":
		file := n.child("file")
		d.add(collection.Record{Ref: o.ref, Kind: "media", Label: file.attr("description"), Date: date(n), Media: &collection.Media{File: file.attr("src"), Checksum: file.attr("checksum"), MIME: file.attr("mime")}}, n)
		if file == nil {
			d.b.Warn("media_missing_file", "", o.ref, "Gramps XML media object has no file")
		}
		for _, child := range n.Children {
			if !slices.Contains([]string{"file", "dateval", "daterange", "datespan", "datestr"}, child.Tag) {
				d.reference(o, o.ref, "", child)
			}
		}
	case "repository":
		d.repository(o, n)
	case "note":
		d.add(collection.Record{Ref: o.ref, Kind: "note", Note: &collection.Note{Text: n.text("text"), Type: n.attr("type")}}, n)
		if n.attr("format") == "1" {
			o.lose("@format")
		}
		for _, child := range n.Children {
			if child.Tag != "text" {
				o.lose(child.Tag)
			}
		}
	}
	if len(o.lost) > 0 {
		d.b.Warn("unconverted", "", o.ref, "Gramps XML "+strings.Join(slices.Sorted(maps.Keys(o.lost)), ", ")+" retained in the native element; not converted")
	}
	return nil
}

func (d *decoder) event(o *object, n *node) {
	d.add(collection.Record{Ref: o.ref, Kind: "event", Label: n.text("type"), Date: date(n), Event: &collection.Event{Description: n.text("description")}}, n)
	for _, child := range n.Children {
		switch child.Tag {
		case "type", "description", "dateval", "daterange", "datespan", "datestr":
		case "place":
			d.b.Link(collection.Link{From: o.ref, To: "place:" + child.attr("hlink"), Kind: "place"})
		case "attribute":
			d.attribute(o, child)
		default:
			d.reference(o, o.ref, "", child)
		}
	}
}

// citation converts Gramps confidence levels 0 (very low) to 4 (very high).
func (d *decoder) citation(o *object, n *node) {
	page, typed := n.text("page"), &collection.Citation{}
	for _, child := range n.Children {
		if child.Tag != "confidence" {
			continue
		}
		if level, err := strconv.ParseInt(child.Text, 10, 64); err == nil && level >= 0 && level <= 4 {
			typed.Confidence = &level
		} else {
			o.lose("confidence")
		}
	}
	d.add(collection.Record{Ref: o.ref, Kind: "citation", Label: page, Fields: []collection.Field{{Name: "Page", Value: page}}, Date: date(n), Citation: typed}, n)
	for _, child := range n.Children {
		switch child.Tag {
		case "page", "dateval", "daterange", "datespan", "datestr", "confidence":
		case "sourceref":
			d.b.Link(collection.Link{From: o.ref, To: "source:" + child.attr("hlink"), Kind: "source"})
		default:
			d.reference(o, o.ref, "", child)
		}
	}
}

// skipObject counts an object without a collection record. Each kind gets a
// diagnostic, so the number of kinds is bounded.
func (d *decoder) skipObject(key string) error {
	if _, seen := d.skipped[key]; !seen && len(d.skipped) == maxSkippedKinds {
		return fmt.Errorf("gramps XML has more than %d kinds of unconverted object", maxSkippedKinds)
	}
	d.skipped[key]++
	return nil
}

// reference converts evidence children shared by many elements; other
// children stay native and are reported under path.
func (d *decoder) reference(o *object, owner, path string, child *node) {
	switch child.Tag {
	case "noteref":
		d.b.Link(collection.Link{From: owner, To: "note:" + child.attr("hlink"), Kind: "note"})
	case "citationref":
		d.b.Link(collection.Link{From: owner, To: "citation:" + child.attr("hlink"), Kind: "citation"})
	case "objref":
		media := &collection.MediaLink{}
		regions := 0
		for _, nested := range child.Children {
			switch {
			case nested.Tag != "region":
				o.lose(path + "objref/" + nested.Tag)
			case regions > 0:
				o.lose(path + "objref/region (additional)")
			default:
				regions++
				if media.Region = convertRegion(nested); media.Region == nil {
					o.lose(path + "objref/region")
				}
			}
		}
		d.b.Link(nativeRef(collection.Link{From: owner, To: "media:" + child.attr("hlink"), Kind: "media", Media: media}, child))
	case "url":
		d.owned(owner, collection.Record{Kind: "url", Label: child.attr("description"), URL: &collection.URL{Path: child.attr("href"), Type: child.attr("type")}}, child)
	default:
		o.lose(path + child.Tag)
	}
}

// owned adds r as a record that Gramps stores inside its owner, numbered per
// owner and kind.
func (d *decoder) owned(owner string, r collection.Record, n *node) string {
	d.counts[r.Kind+"/"+owner]++
	r.Ref = fmt.Sprintf("%s:%s:%d", r.Kind, owner, d.counts[r.Kind+"/"+owner])
	d.add(r, n)
	d.b.Link(collection.Link{From: owner, To: r.Ref, Kind: r.Kind})
	return r.Ref
}

// ownedEvidence links the citations and notes of an owned record and reports
// its other children, except converted fields, under path.
func (d *decoder) ownedEvidence(o *object, ref, path string, n *node, fields ...string) {
	for _, child := range n.Children {
		switch {
		case slices.Contains(fields, child.Tag):
		case child.Tag == "citationref" || child.Tag == "noteref":
			d.reference(o, ref, path, child)
		default:
			o.lose(path + child.Tag)
		}
	}
}

// attribute converts a native attribute owned by a person or event.
func (d *decoder) attribute(o *object, n *node) {
	o.attrs(n, "attribute", "type", "value", "priv")
	ref := d.owned(o.ref, collection.Record{Kind: "attribute", Label: n.attr("type"), Attribute: &collection.Attribute{Type: n.attr("type"), Value: n.attr("value")}}, n)
	d.ownedEvidence(o, ref, "attribute/", n)
}

// address converts a person's address; its date and county have no
// converted field. The label omits the phone, as Gramps address titles do.
func (d *decoder) address(o *object, n *node) {
	o.attrs(n, "address", "priv")
	fields := []string{"street", "locality", "city", "state", "postal", "country", "phone"}
	values, parts := make([]string, len(fields)), []string{}
	for i, field := range fields {
		if values[i] = n.text(field); values[i] != "" && field != "phone" {
			parts = append(parts, values[i])
		}
	}
	address := &collection.Address{Street: &values[0], Locality: &values[1], City: &values[2], State: &values[3], Postal: &values[4], Country: &values[5], Phone: &values[6]}
	ref := d.owned(o.ref, collection.Record{Kind: "address", Label: strings.Join(parts, ", "), Address: address}, n)
	d.ownedEvidence(o, ref, "address/", n, fields...)
}

// association converts a person reference into an association that owns its
// evidence and points to the associated person.
func (d *decoder) association(o *object, n *node) {
	o.attrs(n, "personref", "hlink", "rel", "priv")
	ref := d.owned(o.ref, collection.Record{Kind: "association", Label: n.attr("rel"), Association: &collection.Association{Relationship: n.attr("rel")}}, n)
	d.b.Link(collection.Link{From: ref, To: "person:" + n.attr("hlink"), Kind: "associate"})
	d.ownedEvidence(o, ref, "personref/", n)
}

// convertRegion converts a media region only when all four corners parse,
// lie within 0-100 and form a non-empty rectangle; otherwise it returns nil.
func convertRegion(n *node) *collection.Region {
	var corners [4]int64
	for i, attr := range []string{"corner1_x", "corner1_y", "corner2_x", "corner2_y"} {
		value, err := strconv.ParseInt(n.attr(attr), 10, 64)
		if err != nil || value < 0 || value > 100 {
			return nil
		}
		corners[i] = value
	}
	if corners[0] >= corners[2] || corners[1] >= corners[3] {
		return nil
	}
	return &collection.Region{Left: corners[0], Top: corners[1], Right: corners[2], Bottom: corners[3]}
}

func (d *decoder) person(o *object, n *node) {
	gender, known := map[string]string{"M": "male", "F": "female", "U": "unknown", "": "unknown"}[n.text("gender")]
	if !known {
		gender = "unknown"
		o.lose("gender")
	}
	d.add(collection.Record{Ref: o.ref, Kind: "person", Person: &collection.Person{Gender: gender}}, n)
	primary := false
	var identities []collection.Identity
	for i, child := range n.Children {
		switch child.Tag {
		case "gender", "childof", "parentin":
			// Family records own membership; their references are authoritative.
		case "name":
			isPrimary := !primary && child.attr("alt") != "1"
			primary = primary || isPrimary
			d.name(o, child, fmt.Sprintf("name:%s:%d", o.handle, i+1), isPrimary)
		case "eventref":
			d.eventRef(o, child)
		case "address":
			d.address(o, child)
		case "personref":
			d.association(o, child)
		case "attribute":
			provider := map[string]string{"FamilySearch ID": "familysearch", "Ancestry ID": "ancestry"}[child.attr("type")]
			if provider == "" {
				d.attribute(o, child)
				continue
			}
			id, err := identity.ParseExternalIdentity(provider, child.attr("value"))
			if err != nil {
				o.lose("attribute (invalid " + child.attr("type") + ")")
				continue
			}
			identities = append(identities, collection.Identity{ExternalIdentity: id, Raw: native(child)})
			for _, nested := range child.Children {
				o.lose("attribute/" + nested.Tag)
			}
		default:
			d.reference(o, o.ref, "", child)
		}
	}
	d.b.Update(o.ref, func(r *collection.Record) { r.Identities = identities })
}

func (d *decoder) name(o *object, n *node, ref string, primary bool) {
	surnames := n.children("surname")
	var surname *node
	for _, candidate := range surnames {
		if candidate.attr("prim") != "0" {
			surname = candidate
			break
		}
	}
	if surname == nil && len(surnames) > 0 {
		surname = surnames[0]
	}
	if len(surnames) > 1 {
		o.lose("name/surname")
	}
	given, family, prefix := n.text("first"), "", ""
	if surname != nil {
		o.attrs(surname, "name/surname", "prim", "prefix")
		family, prefix = surname.Text, surname.attr("prefix")
	}
	typed := &collection.Name{Given: given, Surname: family, SurnamePrefix: prefix, Title: n.text("title"), Suffix: n.text("suffix"), Nickname: n.text("nick"), Type: n.attr("type"), Primary: primary}
	d.add(collection.Record{Ref: ref, Kind: "name", Label: collection.NameLabel(typed), Name: typed}, n)
	d.b.Link(collection.Link{From: o.ref, To: ref, Kind: "name"})
	o.attrs(n, "name", "alt", "priv", "type")
	for _, child := range n.Children {
		if !slices.Contains([]string{"first", "surname", "title", "suffix", "nick"}, child.Tag) {
			d.reference(o, ref, "name/", child)
		}
	}
}

// eventRef keeps association metadata separate from its shared event.
// The pinned Gramps importxml.py:1438 creates EventRef with its Primary default
// for both people and families when the role attribute is absent.
func (d *decoder) eventRef(o *object, n *node) {
	role := "Primary"
	o.attrs(n, "eventref", "hlink", "role", "priv")
	if native, found := n.Attrs["role"]; found {
		role = native
	}
	d.b.Link(nativeRef(collection.Link{From: o.ref, To: "event:" + n.attr("hlink"), Kind: "event", Event: &collection.EventLink{Role: role}}, n))
	for _, nested := range n.Children {
		o.lose("eventref/" + nested.Tag)
	}
}

// stated returns a family or repository type the file states; Unknown states
// none, so it stays unset.
func stated(kind string) string {
	if kind == "Unknown" {
		return ""
	}
	return kind
}

func (d *decoder) family(o *object, n *node) {
	r, rel := collection.Record{Ref: o.ref, Kind: "family"}, n.child("rel")
	if kind := stated(rel.attr("type")); kind != "" {
		r.Family = &collection.Family{Type: kind}
	}
	d.add(r, n)
	for _, child := range n.Children {
		switch child.Tag {
		case "rel":
			if child != rel {
				o.lose("rel")
			}
		case "father", "mother":
			d.b.Link(collection.Link{From: o.ref, To: "person:" + child.attr("hlink"), Kind: child.Tag})
		case "childref":
			// Gramps reads an absent relationship as Birth.
			relation := func(field string) collection.ChildRelation {
				if value := child.attr(field); value != "" {
					return collection.ChildRelation{Type: value}
				}
				return collection.ChildRelation{Type: "Birth"}
			}
			d.b.Link(nativeRef(collection.Link{From: o.ref, To: "person:" + child.attr("hlink"), Kind: "child",
				Child: &collection.ChildLink{Father: relation("frel"), Mother: relation("mrel")}}, child))
			for _, nested := range child.Children {
				o.lose("childref/" + nested.Tag)
			}
		case "eventref":
			d.eventRef(o, child)
		default:
			d.reference(o, o.ref, "", child)
		}
	}
}

func (d *decoder) place(o *object, n *node) {
	names, title := n.children("pname"), n.text("ptitle")
	label := title
	if len(names) > 0 {
		label = names[0].attr("value")
		o.attrs(names[0], "pname", "value")
		if len(names[0].Children) > 0 {
			o.lose("pname/date")
		}
	}
	place := &collection.Place{Name: label, Type: n.attr("type")}
	if len(names) > 1 {
		o.lose("pname")
	}
	if title != "" && title != label {
		o.lose("ptitle")
	}
	if coord := n.child("coord"); coord != nil {
		place.Latitude, place.Longitude = coord.attr("lat"), coord.attr("long")
	}
	d.add(collection.Record{Ref: o.ref, Kind: "place", Label: label, Place: place}, n)
	parents := 0
	for _, child := range n.Children {
		switch child.Tag {
		case "ptitle", "pname", "coord":
		case "placeref":
			if parents++; parents > 1 {
				o.lose("placeref")
				continue
			}
			d.b.Link(nativeRef(collection.Link{From: o.ref, To: "place:" + child.attr("hlink"), Kind: "parent_place"}, child))
			for _, nested := range child.Children {
				o.lose("placeref/" + nested.Tag)
			}
		default:
			d.reference(o, o.ref, "", child)
		}
	}
}

// repository converts a repository and its first address. The record is
// added before the children, whose urls add records of their own.
func (d *decoder) repository(o *object, n *node) {
	var repository *collection.Repository
	if kind := stated(n.text("type")); kind != "" {
		repository = &collection.Repository{Type: kind}
	}
	var address *collection.Address
	if addresses := n.children("address"); len(addresses) > 0 {
		first := addresses[0]
		text := func(field string) *string { value := first.text(field); return &value }
		address = &collection.Address{Street: text("street"), City: text("city"), State: text("state"), Postal: text("postal"), Country: text("country"), Phone: text("phone")}
		for _, nested := range first.Children {
			if !slices.Contains([]string{"street", "city", "state", "postal", "country", "phone"}, nested.Tag) {
				o.lose("address/" + nested.Tag)
			}
		}
		if len(addresses) > 1 {
			o.lose("address")
		}
	}
	d.add(collection.Record{Ref: o.ref, Kind: "repository", Label: n.text("rname"), Address: address, Repository: repository}, n)
	for _, child := range n.Children {
		switch child.Tag {
		case "rname", "type", "address":
		default:
			d.reference(o, o.ref, "", child)
		}
	}
}

// primaryEvents follows Gramps's XML import: a person's first Primary-role
// Birth and Death references become the selected vital events.
func (d *decoder) primaryEvents(s *collection.Snapshot) {
	seen := map[string]bool{}
	positions := map[string]int{}
	for i := range s.Links {
		link := &s.Links[i]
		if link.Kind != "event" {
			continue
		}
		order := positions[link.From]
		link.Event.Order = &order
		positions[link.From]++
		if !strings.HasPrefix(link.From, "person:") || link.EventRole() != "Primary" {
			continue
		}
		event, ok := d.b.Lookup(link.To)
		if !ok {
			continue
		}
		kind := collection.VitalKind(event.Label)
		if kind != "" && !seen[link.From+"/"+kind] {
			seen[link.From+"/"+kind] = true
			link.Event.Preferred = true
		}
	}
	for _, key := range slices.Sorted(maps.Keys(d.skipped)) {
		s.Diagnostics = append(s.Diagnostics, collection.Diagnostic{Severity: "info", Code: "unconverted_section", Message: fmt.Sprintf("Gramps XML %s (%d) has no collection record; it remains only in the original file", key, d.skipped[key])})
	}
}

// date converts a native Gramps XML date element into the expression that
// dates.ParseDate reads. Dual-dated and unrecognized forms keep their
// original element and are converted as reviewed text.
func date(n *node) *collection.Date {
	for _, child := range n.Children {
		switch child.Tag {
		case "datestr":
			return &collection.Date{Raw: child.element(), Kind: collection.DateKindText, Text: child.attr("val")}
		case "dateval", "daterange", "datespan":
			return nativeDate(child)
		}
	}
	return nil
}

func nativeDate(n *node) *collection.Date {
	result := &collection.Date{Raw: n.element(), Kind: collection.DateKindUnrecognized}
	for key := range n.Attrs {
		if !slices.Contains([]string{"val", "start", "stop", "type", "quality", "cformat", "newyear"}, key) {
			return result
		}
	}
	text := ""
	switch n.Tag {
	case "dateval":
		prefix, ok := map[string]string{"": "", "before": "before ", "after": "after ", "about": "about ", "from": "from ", "to": "to "}[n.attr("type")]
		if !ok {
			return result
		}
		text = prefix + n.attr("val")
	case "daterange":
		text = "between " + n.attr("start") + " and " + n.attr("stop")
	case "datespan":
		text = "from " + n.attr("start") + " to " + n.attr("stop")
	}
	if quality := n.attr("quality"); quality == "estimated" || quality == "calculated" {
		text = quality + " " + text
	} else if quality != "" {
		return result
	}
	suffix := slices.DeleteFunc([]string{n.attr("cformat"), n.attr("newyear")}, func(part string) bool { return part == "" })
	if len(suffix) > 0 {
		text += " (" + strings.Join(suffix, ", ") + ")"
	}
	if _, err := dates.ParseDate(text); err == nil {
		result.Kind, result.Text = collection.DateKindGramps, text
	}
	return result
}
