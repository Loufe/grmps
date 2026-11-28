package rootsmagic

import (
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/identity"
)

type recordSpec struct{ table, kind, id, label string }

var specs = []recordSpec{
	{"PersonTable", "person", "PersonID", ""}, {"NameTable", "name", "NameID", ""},
	{"FamilyTable", "family", "FamilyID", ""}, {"EventTable", "event", "EventID", "Details"},
	{"PlaceTable", "place", "PlaceID", "Name"}, {"SourceTable", "source", "SourceID", "Name"},
	{"CitationTable", "citation", "CitationID", "CitationName"}, {"MultimediaTable", "media", "MediaID", "Caption"},
	{"TaskTable", "task", "TaskID", "Name"}, {"AddressTable", "address", "AddressID", "Name"},
	{"URLTable", "url", "LinkID", "Name"}, {"WitnessTable", "witness", "WitnessID", ""},
	{"SourceTemplateTable", "source_template", "TemplateID", "Name"}, {"PayloadTable", "payload", "RecID", "Title"},
}
var owners = map[int64]string{0: "person", 1: "family", 2: "event", 3: "source", 4: "citation", 5: "place", 6: "task", 7: "name", 11: "media"}

func decode(b *collection.Builder, raw []collection.Table, budget *readBudget) error {
	tables := make(map[string]collection.Table, len(raw))
	for _, table := range raw {
		tables[table.Name] = table
	}
	if err := validateSchema(tables); err != nil {
		return err
	}
	if err := decodeRecords(b, tables, budget); err != nil {
		return err
	}
	decodeNamesAndFamilies(b, tables)
	decodeEvents(b, tables)
	decodeEvidenceLinks(b, tables)
	decodeOwnedLinks(b, tables)
	decodeWitnesses(b, tables)
	decodeAncestryIdentities(b, tables)
	decodeFamilySearchIdentities(b, tables)
	return nil
}

func validateSchema(tables map[string]collection.Table) error {
	for _, table := range []struct {
		name     string
		required []string
	}{
		{"PersonTable", []string{"PersonID"}}, {"NameTable", []string{"NameID", "OwnerID", "Given", "Surname"}},
		{"FamilyTable", []string{"FamilyID", "FatherID", "MotherID"}}, {"ChildTable", []string{"RecID", "ChildID", "FamilyID"}},
	} {
		t, exists := tables[table.name]
		if !exists {
			return fmt.Errorf("unsupported RootsMagic schema: missing %s", table.name)
		}
		for _, column := range table.required {
			if !slices.Contains(t.Columns, column) {
				return fmt.Errorf("unsupported RootsMagic schema: %s lacks %s", table.name, column)
			}
		}
	}
	return nil
}

func decodeRecords(b *collection.Builder, tables map[string]collection.Table, budget *readBudget) error {
	for _, spec := range specs {
		for _, row := range tables[spec.table].Rows {
			id, ok := row[spec.id].(int64)
			if !ok || id <= 0 {
				return fmt.Errorf("%s contains an invalid %s", spec.table, spec.id)
			}
			if spec.kind == "witness" && row.Integer("PersonID") != 0 {
				continue
			}
			r := collection.Record{Ref: collection.Ref(spec.kind, id), Kind: spec.kind, Label: row.String(spec.label), Raw: row, Private: row.Integer("IsPrivate") != 0}
			// RootsMagic stores repositories in AddressTable, distinct from
			// person/family mailing addresses. Raw rows remain unchanged.
			if spec.kind == "address" && row.Integer("AddressType") == 1 {
				r.Kind, r.Ref = "repository", collection.Ref("repository", id)
			}
			decodeTyped(b, &r, row)
			if raw, exists := row["Date"]; exists && raw != nil {
				text, ok := raw.(string)
				if !ok {
					b.Warn("invalid_date", spec.table, r.Ref, "native Date is not text")
				} else {
					date := collection.DecodeDate(text)
					r.Date = &date
					if date.Kind == collection.DateKindUnrecognized {
						b.Warn("unknown_date", spec.table, r.Ref, "native date encoding is unrecognized; raw value retained")
					}
				}
			}
			if spec.kind == "source" || spec.kind == "citation" {
				fields, err := xmlFields(row["Fields"])
				if err != nil {
					message := err.Error()
					if err := budget.retain(int64(128 + len(message))); err != nil {
						return err
					}
					b.Warn("invalid_xml", spec.table, r.Ref, message)
				} else {
					for _, field := range fields {
						if err := budget.retain(int64(64 + len(field.Name) + len(field.Value))); err != nil {
							return err
						}
					}
					r.Fields = fields
				}
			}
			b.Add(r)
		}
	}
	return nil
}

// link adds a link to a native identity; zero means none. A native link row
// supplies the reference's privacy and metadata.
func link(b *collection.Builder, from, kind, target string, id int64, raw collection.Row) {
	if id != 0 {
		b.Link(nativeLink(collection.Link{From: from, To: collection.Ref(target, id), Kind: kind}, raw))
	}
}

func decodeNamesAndFamilies(b *collection.Builder, tables map[string]collection.Table) {
	for _, row := range tables["NameTable"].Rows {
		link(b, collection.Ref("person", row.Integer("OwnerID")), "name", "name", row.Integer("NameID"), nil)
	}
	for _, row := range tables["FamilyTable"].Rows {
		ref := collection.Ref("family", row.Integer("FamilyID"))
		link(b, ref, "father", "person", row.Integer("FatherID"), nil)
		link(b, ref, "mother", "person", row.Integer("MotherID"), nil)
	}
	for _, row := range tables["ChildTable"].Rows {
		if row.Integer("FamilyID") <= 0 || row.Integer("ChildID") <= 0 {
			b.Warn("invalid_relationship", "ChildTable", "", "child membership has an invalid family/person identity; raw row retained")
			continue
		}
		link(b, collection.Ref("family", row.Integer("FamilyID")), "child", "person", row.Integer("ChildID"), row)
	}
}

func decodeEvents(b *collection.Builder, tables map[string]collection.Table) {
	factNames := make(map[int64]string)
	for _, row := range tables["FactTypeTable"].Rows {
		factNames[row.Integer("FactTypeID")] = row.String("Name")
	}
	for _, row := range tables["EventTable"].Rows {
		ref := collection.Ref("event", row.Integer("EventID"))
		b.Update(ref, func(r *collection.Record) { r.Label = factNames[row.Integer("EventType")] })
		ownerLink(b, row, "EventTable", ref, "event")
		link(b, ref, "place", "place", row.Integer("PlaceID"), nil)
		link(b, ref, "site", "place", row.Integer("SiteID"), nil)
	}
}

func decodeEvidenceLinks(b *collection.Builder, tables map[string]collection.Table) {
	for _, row := range tables["CitationTable"].Rows {
		if row.Integer("SourceID") <= 0 {
			b.Warn("missing_citation_source", "CitationTable", collection.Ref("citation", row.Integer("CitationID")), "citation has no valid source identity; raw row retained")
		}
		link(b, collection.Ref("citation", row.Integer("CitationID")), "source", "source", row.Integer("SourceID"), nil)
	}
	for _, row := range tables["SourceTable"].Rows {
		link(b, collection.Ref("source", row.Integer("SourceID")), "template", "source_template", row.Integer("TemplateID"), nil)
	}
	for _, row := range tables["PlaceTable"].Rows {
		link(b, collection.Ref("place", row.Integer("PlaceID")), "parent_place", "place", row.Integer("MasterID"), nil)
	}
}

func decodeOwnedLinks(b *collection.Builder, tables map[string]collection.Table) {
	for _, spec := range []struct{ table, kind, id string }{
		{"CitationLinkTable", "citation", "CitationID"}, {"MediaLinkTable", "media", "MediaID"},
		{"URLTable", "url", "LinkID"}, {"TaskLinkTable", "task", "TaskID"},
		{"AddressLinkTable", "address", "AddressID"}, {"PayloadTable", "payload", "RecID"},
	} {
		for _, row := range tables[spec.table].Rows {
			target, kind := collection.Ref(spec.kind, row.Integer(spec.id)), spec.kind
			if spec.kind == "address" {
				if repository, ok := b.Lookup(collection.Ref("repository", row.Integer(spec.id))); ok {
					target = repository.Ref
					if row.Integer("OwnerType") == 3 {
						kind = "repository"
					}
				}
			}
			ownerLink(b, row, spec.table, target, kind)
		}
	}
}

// decodeWitnesses links a person who shares an event to it with the
// RoleTable name of the role, as the other adapters link an event's
// participants. Only a witness who is no person in the file stays a record.
func decodeWitnesses(b *collection.Builder, tables map[string]collection.Table) {
	roles := map[int64]string{}
	for _, row := range tables["RoleTable"].Rows {
		roles[row.Integer("RoleID")] = row.String("RoleName")
	}
	for _, row := range tables["WitnessTable"].Rows {
		event := collection.Ref("event", row.Integer("EventID"))
		if row.Integer("PersonID") == 0 {
			link(b, event, "witness", "witness", row.Integer("WitnessID"), row)
			continue
		}
		role := roles[row.Integer("Role")]
		if role == "" {
			role = "Unknown"
			b.Warn("unknown_role", "WitnessTable", event, fmt.Sprintf("witness role %d has no RoleTable name; using Unknown pending review", row.Integer("Role")))
		}
		if row.Text("Note") != "" {
			b.Warn("witness_note", "WitnessTable", event, "witness note is unconverted; raw row retained")
		}
		b.Link(nativeLink(collection.Link{From: collection.Ref("person", row.Integer("PersonID")), To: event, Kind: "event", Event: &collection.EventLink{Role: role}}, row))
	}
}

func decodeAncestryIdentities(b *collection.Builder, tables map[string]collection.Table) {
	uninterpretedIdentities := map[int64]int{}
	for _, row := range tables["AncestryTable"].Rows {
		if _, valid := row["LinkType"].(int64); !valid {
			b.Warn("invalid_identity_type", "AncestryTable", "", "identity type is not an integer; raw link retained")
			continue
		}
		switch row.Integer("LinkType") {
		case 0:
			ancestryIdentity(b, row)
		case 4:
			ancestrySupportingKey(b, row, "citation")
		case 11:
			ancestrySupportingKey(b, row, "media")
		default:
			uninterpretedIdentities[row.Integer("LinkType")]++
		}
	}
	for _, code := range slices.Sorted(maps.Keys(uninterpretedIdentities)) {
		b.Warn("unknown_identity_type", "AncestryTable", "", fmt.Sprintf("%d TreeShare links with unsupported type %d retained as raw rows", uninterpretedIdentities[code], code))
	}
}

func decodeFamilySearchIdentities(b *collection.Builder, tables map[string]collection.Table) {
	for _, row := range tables["FamilySearchTable"].Rows {
		ref := collection.Ref("person", row.Integer("rmID"))
		if kind, ok := row["LinkType"].(int64); !ok || kind != 0 {
			b.Warn("unknown_identity_type", "FamilySearchTable", ref, "only FamilySearch person links are interpreted; raw row retained")
			continue
		}
		if _, ok := b.Lookup(ref); !ok {
			b.Warn("missing_identity_owner", "FamilySearchTable", ref, "FamilySearch link refers to a missing person")
			continue
		}
		id, err := identity.ParseExternalIdentity("familysearch", row.String("fsID"))
		if err != nil || row.String("TreeID") != "" {
			b.Warn("unknown_identity", "FamilySearchTable", ref, "invalid or non-public-tree FamilySearch identity; raw row retained")
			continue
		}
		b.Update(ref, func(r *collection.Record) {
			r.Identities = append(r.Identities, collection.Identity{ExternalIdentity: id, Raw: row})
		})
	}
}

func ownerLink(b *collection.Builder, row collection.Row, table, target, kind string) {
	code, valid := row["OwnerType"].(int64)
	owner, exists := owners[code]
	if !valid {
		b.Warn("invalid_owner", table, target, "owner code is not an integer; raw association retained")
		return
	}
	if !exists {
		b.Warn("unknown_owner", table, target, fmt.Sprintf("unknown owner code %d; raw association retained", row.Integer("OwnerType")))
		return
	}
	l := collection.Link{From: collection.Ref(owner, row.Integer("OwnerID")), To: target, Kind: kind}
	if kind == "event" {
		// EventTable privacy and evidence describe the event, not its owner reference.
		// The complete native row remains on that event and in the raw tables.
		role := "Primary"
		if owner == "family" {
			role = "Family"
		}
		l.Event = &collection.EventLink{Role: role, Preferred: row.Integer("IsPrimary") != 0}
		b.Link(l)
		return
	}
	b.Link(nativeLink(l, row))
}

// nameTypes maps NameTable.NameType codes to Gramps name types. Codes with no
// Gramps equivalent become custom types; 0 (undefined) keeps the default.
// https://sqlitetoolsforrootsmagic.com/understanding-the-rootsmagic-8-database-type-decodes/
var nameTypes = map[int64]string{0: "", 1: "Also Known As", 2: "Birth Name", 3: "Immigrant", 4: "Maiden", 5: "Married Name", 6: "Nickname", 7: "Other Spelling"}

func decodeName(b *collection.Builder, row collection.Row, ref string) *collection.Name {
	name := &collection.Name{Given: row.String("Given"), Surname: row.String("Surname"), Title: row.String("Prefix"), Suffix: row.String("Suffix"), Nickname: row.String("Nickname"),
		Note: row.Text("Note"), Primary: row.Integer("IsPrimary") != 0}
	switch code := row["NameType"].(type) {
	case nil:
	case int64:
		kind, known := nameTypes[code]
		if !known {
			kind = fmt.Sprintf("RootsMagic name type %d", code)
			b.Warn("unknown_name_type", "NameTable", ref, fmt.Sprintf("unknown name type code %d; imported as custom type %q", code, kind))
		}
		name.Type = kind
	default:
		b.Warn("invalid_name_type", "NameTable", ref, "native NameType is not an integer; using the default name type")
	}
	return name
}
func xmlFields(value any) ([]collection.Field, error) {
	var text string
	switch value := value.(type) {
	case nil:
		return nil, nil
	case string:
		text = value
	case collection.Blob:
		if len(value.Base64) > base64.StdEncoding.EncodedLen(maxValueBytes) {
			return nil, fmt.Errorf("source Fields exceeds value limit (%d bytes)", maxValueBytes)
		}
		data, err := base64.StdEncoding.DecodeString(value.Base64)
		if err != nil {
			return nil, err
		}
		text = string(data)
	default:
		return nil, fmt.Errorf("source Fields has unsupported native type")
	}
	if len(text) > maxValueBytes {
		return nil, fmt.Errorf("source Fields exceeds value limit (%d bytes)", maxValueBytes)
	}
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	decoder := xml.NewDecoder(strings.NewReader(text))
	var path []string
	var fields []collection.Field
	rootSeen := false
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			if !rootSeen {
				return nil, fmt.Errorf("decode source XML: missing root element")
			}
			return fields, nil
		}
		if err != nil {
			return nil, fmt.Errorf("decode source XML: %w", err)
		}
		switch token := token.(type) {
		case xml.StartElement:
			if len(path) == 0 {
				if rootSeen {
					return nil, fmt.Errorf("decode source XML: multiple root elements")
				}
				rootSeen = true
			}
			if len(path) >= 128 {
				return nil, fmt.Errorf("decode source XML: nesting exceeds 128 elements")
			}
			if len(path) == 2 && path[1] == "Fields" && token.Name.Local == "Field" {
				if len(fields) >= maxXMLFields {
					return nil, fmt.Errorf("decode source XML: more than %d fields", maxXMLFields)
				}
				var field collection.Field
				if err := decoder.DecodeElement(&field, &token); err != nil {
					return nil, fmt.Errorf("decode source XML: %w", err)
				}
				fields = append(fields, field)
				continue
			}
			path = append(path, token.Name.Local)
		case xml.EndElement:
			path = path[:len(path)-1]
		}
	}
}

const maxXMLFields = 1 << 16

func ancestryIdentity(b *collection.Builder, row collection.Row) {
	ref := collection.Ref("person", row.Integer("rmID"))
	if _, ok := b.Lookup(ref); !ok {
		b.Warn("missing_identity_owner", "AncestryTable", ref, "TreeShare identity refers to a missing person")
		return
	}
	// TreeShare's compound person key includes its record namespace and tree.
	// Retain the full key and use its tree component rather than a local rmID.
	id, err := identity.ParseExternalIdentity("ancestry", row.String("anID"))
	if err != nil {
		b.Warn("unknown_identity", "AncestryTable", ref, err.Error()+"; raw link retained")
		return
	}
	b.Update(ref, func(r *collection.Record) {
		r.Identities = append(r.Identities, collection.Identity{ExternalIdentity: id, Raw: row})
	})
}

// Supporting TreeShare keys are opaque record locators, not person identities.
// Source fields carry them into owner-specific evidence notes and supporting
// content fingerprints, without inferring URLs or approving identity matches.
func ancestrySupportingKey(b *collection.Builder, row collection.Row, kind string) {
	ref := collection.Ref(kind, row.Integer("rmID"))
	if _, ok := b.Lookup(ref); !ok {
		b.Warn("missing_identity_owner", "AncestryTable", ref, "TreeShare link refers to a missing "+kind)
		return
	}
	if row.String("anID") == "" {
		b.Warn("unknown_identity", "AncestryTable", ref, "empty TreeShare supporting key; raw link retained")
		return
	}
	b.Update(ref, func(r *collection.Record) {
		for _, key := range []string{"anID", "TreeID", "anVersion"} {
			if value := row.String(key); value != "" {
				r.Fields = append(r.Fields, collection.Field{Name: "RootsMagic TreeShare " + key, Value: value})
			}
		}
	})
}
