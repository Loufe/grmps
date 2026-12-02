package resource

// Documents grmps authors itself, such as previews, results and reports, are structs owned by the package that builds them and print in field declaration order. Records, request bodies and server responses stay Objects, keeping unknown fields. The shapes below recur across packages.

// RecordRef names one record. GrampsID is omitted for a record without one, such as a tag.
type RecordRef struct {
	Type     string `json:"type"`
	Handle   string `json:"handle"`
	GrampsID string `json:"gramps_id,omitempty"`
}

// RefOf names a record of kind.
func RefOf(kind Type, record Object) RecordRef {
	return RecordRef{Type: kind.Singular, Handle: record.Str("handle"), GrampsID: record.Str("gramps_id")}
}

// TitledRef names a record with its title from Type.Title, for a document
// that keeps no summary the title could be read from.
type TitledRef struct {
	RecordRef
	Title string `json:"title"`
}

// TitledRefOf names a record of kind with its title.
func TitledRefOf(kind Type, record Object) TitledRef {
	return TitledRef{RefOf(kind, record), kind.Title(record)}
}

// String names the record by its Gramps ID, or by its handle without one.
func (r RecordRef) String() string {
	if r.GrampsID != "" {
		return r.Type + " " + r.GrampsID
	}
	return r.Type + " " + r.Handle
}

// Listing is a list grmps prints with its count: its records, how many there are, the total the server reported (null when unknown) and whether the list is complete.
type Listing[T any] struct {
	Records  []T  `json:"records"`
	Count    int  `json:"count"`
	Total    *int `json:"total"`
	Complete bool `json:"complete"`
}

// ListingOf lists records, printing an empty list rather than null.
func ListingOf[T any](records []T, total *int, complete bool) Listing[T] {
	if records == nil {
		records = []T{}
	}
	return Listing[T]{Records: records, Count: len(records), Total: total, Complete: complete}
}

// CompleteListing lists every record there is.
func CompleteListing[T any](records []T) Listing[T] {
	total := len(records)
	return ListingOf(records, &total, true)
}

// SectionCount is how much of one section a view read. Total is absent for a hierarchy, whose boundary lists the places it did not read; a listing has no boundary.
type SectionCount struct {
	Count    int      `json:"count"`
	Total    *int     `json:"total,omitempty"`
	Complete bool     `json:"complete"`
	Boundary []string `json:"boundary,omitzero"`
}

// NoteExcerpt is a linked note: its identity, type and text shortened to 320 characters, and whether it was shortened.
type NoteExcerpt struct {
	Handle    string `json:"handle"`
	GrampsID  string `json:"gramps_id"`
	Type      any    `json:"type"`
	Text      string `json:"text"`
	Truncated bool   `json:"truncated"`
}

// ExcerptOf shortens a note to 320 characters.
func ExcerptOf(note Object) NoteExcerpt {
	text := note.Obj("text").Str("string")
	return NoteExcerpt{Handle: note.Str("handle"), GrampsID: note.Str("gramps_id"), Type: note["type"], Text: Shorten(text, 320), Truncated: len([]rune(text)) > 320}
}
