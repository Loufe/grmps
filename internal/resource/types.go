package resource

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/nativecode"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource/schema"
)

// Type is one record collection: its API name and the singular noun that
// search results and messages use. Types are comparable values; the CLI names
// them by their variables and finds user input with Find.
type Type struct{ Name, Singular string }

// The record collections the CLI reads and writes.
var (
	People       = Type{"people", "person"}
	Families     = Type{"families", "family"}
	Events       = Type{"events", "event"}
	Places       = Type{"places", "place"}
	Sources      = Type{"sources", "source"}
	Citations    = Type{"citations", "citation"}
	Repositories = Type{"repositories", "repository"}
	Media        = Type{"media", "media"}
	Notes        = Type{"notes", "note"}
	Tags         = Type{"tags", "tag"}
)

// Types lists every record collection the CLI reads and writes.
var Types = []Type{People, Families, Events, Places, Sources, Citations, Repositories, Media, Notes, Tags}

// String is the type's API name.
func (t Type) String() string { return t.Name }

// Compare orders types by API name, the order grouped requests are sent in.
func (t Type) Compare(u Type) int { return strings.Compare(t.Name, u.Name) }

// MarshalText writes the type's API name, the form saved plans store.
func (t Type) MarshalText() ([]byte, error) { return []byte(t.Name), nil }

// UnmarshalText reads a saved API name, refusing singular nouns and unknown
// names.
func (t *Type) UnmarshalText(text []byte) error {
	kind, found := Find(string(text))
	if !found || kind.Name != string(text) {
		return fmt.Errorf("unknown record type %q", text)
	}
	*t = kind
	return nil
}

// Kind identifies the type to the pinned API schema.
func (t Type) Kind() schema.Kind { return schema.Kind{Name: t.Name, Singular: t.Singular} }

// Class is the native class of the type's records.
func Class(t Type) string { return t.Kind().Class() }

// HasIDs reports whether records of this type carry Gramps IDs; tags do not.
func (t Type) HasIDs() bool { return t != Tags }

// IDPrefix is the letter of the type's default Gramps ID format, such as I
// in I0001; tags have none.
func (t Type) IDPrefix() string { return idPrefixes[t] }

var idPrefixes = map[Type]string{People: "I", Families: "F", Events: "E", Places: "P", Sources: "S", Citations: "C", Repositories: "R", Media: "O", Notes: "N"}

// HasEvents reports whether records of this type hold event references:
// people and families.
func (t Type) HasEvents() bool { return t == People || t == Families }

// Summary selects a few readable fields for list and search output.
type Summary struct {
	Keys    string // top-level fields requested from the server
	Profile bool   // also request profile=self
	Fields  func(record, profile Object) Object
}

// Summary returns the type's list and search summary.
func (t Type) Summary() Summary { return summaries[t] }

var summaries = map[Type]Summary{
	People: {"handle,gramps_id,profile", true, func(r, p Object) Object {
		return Object{"name": cmp.Or(p.Str("name_display"), NameText(r.Obj("primary_name"))), "sex": p.Str("sex"), "birth": eventText(p.Obj("birth")), "death": eventText(p.Obj("death"))}
	}},
	Families: {"handle,gramps_id,type,father_handle,mother_handle,child_ref_list,profile", true, familySummaryFields},
	Events: {"handle,gramps_id,type,date,description,profile", true, func(r, p Object) Object {
		date := p.Str("date")
		if date == "" {
			date = dates.DateText(r.Obj("date"))
		}
		return Object{"summary": p.Str("summary"), "type": r.Str("type"), "date": date, "place": p.Str("place_name"), "description": r.Str("description")}
	}},
	Places: {"handle,gramps_id,profile", true, func(r, p Object) Object {
		return Object{"name": cmp.Or(p.Str("name"), PlaceName(r)), "type": p.Str("type")}
	}},
	Sources: {"handle,gramps_id,title,author,pubinfo,abbrev,reporef_list,attribute_list", false, func(r, _ Object) Object {
		summary := Object{"title": r.Str("title"), "author": r.Str("author"), "publication": r.Str("pubinfo"), "abbreviation": r.Str("abbrev"), "repositories": r["reporef_list"]}
		AddOriginalURLSummary(summary, r)
		return summary
	}},
	Citations: {"handle,gramps_id,confidence,date,page,attribute_list,profile", true, func(r, p Object) Object {
		level := ""
		if n, ok := r["confidence"].(json.Number); ok {
			if i, err := n.Int64(); err == nil && i >= 0 && int(i) < len(nativecode.ConfidenceNames) {
				level = nativecode.ConfidenceNames[i]
			}
		}
		date, page := p.Str("date"), p.Str("page")
		if date == "" {
			date = dates.DateText(r.Obj("date"))
		}
		if page == "" {
			page = r.Str("page")
		}
		summary := Object{"page": page, "date": date, "source": p.Obj("source").Str("title"), "confidence": level}
		AddOriginalURLSummary(summary, r)
		return summary
	}},
	Repositories: {"handle,gramps_id,name,type,urls", false, func(r, _ Object) Object {
		return Object{"name": r.Str("name"), "type": r.Str("type"), "urls": r["urls"]}
	}},
	Media: {"handle,gramps_id,desc,path,mime,date,attribute_list,profile", true, func(r, p Object) Object {
		date := p.Str("date")
		if date == "" {
			date = dates.DateText(r.Obj("date"))
		}
		summary := Object{"desc": r.Str("desc"), "path": r.Str("path"), "mime": r.Str("mime"), "date": date}
		AddOriginalURLSummary(summary, r)
		for _, attr := range List(r["attribute_list"]) {
			if AttributeType(attr) == OriginalFilenameAttribute {
				summary["original_filename"] = attr["value"]
			}
		}
		return summary
	}},
	Notes: {"handle,gramps_id,type,text", false, func(r, _ Object) Object {
		return Object{"type": r.Str("type"), "text": Shorten(r.Obj("text").Str("string"), 160)}
	}},
	Tags: {"handle,name", false, func(r, _ Object) Object {
		return Object{"name": r.Str("name")}
	}},
}

// Title names a native record in one line: a person's name, a family's
// relationship and marriage, an event's type, date and description, a
// place's title or name, a source's title, a citation's page, a media
// record's description, a note's shortened text, or a repository's or tag's
// name. The profile the server adds with profile=self fills in a person's or
// place's name when the record was read without its name fields.
func (t Type) Title(record Object) string {
	switch t {
	case People:
		return cmp.Or(NameText(record.Obj("primary_name")), record.Obj("profile").Str("name_display"))
	case Places:
		return cmp.Or(PlaceName(record), record.Obj("profile").Str("name"))
	}
	if t.Summary().Fields == nil {
		// A title is only display text, so a result built without its type
		// must not fail a write that has already committed.
		return ""
	}
	summary := t.Summary().Detail(record)
	switch t {
	case Families:
		return output.Join(" ", summary.Str("relationship"), summary.Str("marriage"))
	case Events:
		kind, description := summary.Str("type"), summary.Str("description")
		if description == kind {
			description = ""
		}
		return output.Join(" ", kind, summary.Str("date"), description)
	}
	return summary.Str(titleFields[t])
}

var titleFields = map[Type]string{Sources: "title", Citations: "page", Repositories: "name", Media: "desc", Notes: "text", Tags: "name"}

// Find returns the record type with this API name or singular noun.
func Find(name string) (Type, bool) {
	i := slices.IndexFunc(Types, func(t Type) bool { return t.Name == name || t.Singular == name })
	if i < 0 {
		return Type{}, false
	}
	return Types[i], true
}

// Of reduces a record to its handle, Gramps ID and summary fields, dropping
// empty values.
func (s Summary) Of(record Object) Object {
	return s.of(record, Object{"handle": record["handle"], "gramps_id": record["gramps_id"]})
}

// Detail is Of without the handle and Gramps ID, for a document that prints
// the record's identity first in a RecordRef.
func (s Summary) Detail(record Object) Object { return s.of(record, Object{}) }

func (s Summary) of(record, out Object) Object {
	for key, value := range s.Fields(record, record.Obj("profile")) {
		out[key] = value
	}
	for key, value := range out {
		switch v := value.(type) {
		case nil:
			delete(out, key)
		case string:
			if v == "" {
				delete(out, key)
			}
		case []string:
			if len(v) == 0 {
				delete(out, key)
			}
		}
	}
	return out
}

func eventText(event Object) string {
	var parts []string
	for _, key := range []string{"date", "place_name"} {
		if value := event.Str(key); value != "" {
			parts = append(parts, value)
		}
	}
	return strings.Join(parts, ", ")
}

// Shorten collapses whitespace and truncates text to limit runes.
func Shorten(text string, limit int) string {
	text = strings.Join(strings.Fields(text), " ")
	if runes := []rune(text); len(runes) > limit {
		return string(runes[:limit-1]) + "…"
	}
	return text
}
