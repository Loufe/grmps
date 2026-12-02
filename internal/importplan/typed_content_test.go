package importplan

import (
	"reflect"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/identity"
	"github.com/Loufe/grmps/internal/resource"
)

// typedSnapshot holds one record of each typed kind, linked to its owners, in
// the format-neutral form every adapter decodes to.
func typedSnapshot(t *testing.T, change func(*collection.Snapshot)) *collection.Snapshot {
	t.Helper()
	text := func(value string) *string { return &value }
	confidence := int64(2)
	order := 0
	private := false
	// Owned and related records fingerprint through their people's identities.
	identities := func(id string) []collection.Identity {
		return []collection.Identity{{ExternalIdentity: identity.ExternalIdentity{Provider: "familysearch", Tree: "family-tree", ID: id}}}
	}
	s := &collection.Snapshot{
		Records: []collection.Record{
			{Ref: "person:1", Kind: "person", Label: "Ada Example", Person: &collection.Person{Gender: "female"}, Evidence: []collection.EvidenceText{{Label: "Note", Text: "Person note"}}, Identities: identities("TEST-1")},
			{Ref: "name:1", Kind: "name", Label: "Ada Example", Name: &collection.Name{Given: "Ada", Surname: "Example", Type: "Birth Name", Primary: true}},
			{Ref: "family:1", Kind: "family"},
			{Ref: "person:2", Kind: "person", Label: "Child Example", Person: &collection.Person{Gender: "unknown"}, Identities: identities("TEST-2")},
			{Ref: "event:1", Kind: "event", Label: "Birth", Event: &collection.Event{Description: "Born at home"}},
			{Ref: "place:1", Kind: "place", Label: "Example town", Place: &collection.Place{Name: "Example town"}},
			{Ref: "citation:1", Kind: "citation", Label: "Entry 4", Citation: &collection.Citation{Confidence: &confidence}, Evidence: []collection.EvidenceText{{Label: "ActualText", Text: "Transcript"}}},
			{Ref: "source:1", Kind: "source", Label: "Example register"},
			{Ref: "repository:1", Kind: "repository", Label: "Example archive", Address: &collection.Address{City: text("Example city")}, Repository: &collection.Repository{URLs: []collection.URL{{Path: "https://example.invalid/archive", Type: "Web Home"}}}},
			{Ref: "media:1", Kind: "media", Label: "Scan", Media: &collection.Media{File: "scan.jpg", Folder: "scans"}},
			{Ref: "note:1", Kind: "note", Note: &collection.Note{Text: "Shared note", Type: "Research"}},
			{Ref: "attribute:1", Kind: "attribute", Label: "Occupation", Attribute: &collection.Attribute{Type: "Occupation", Value: "Weaver"}},
			{Ref: "association:1", Kind: "association", Label: "Godmother", Association: &collection.Association{Relationship: "Godmother"}},
			{Ref: "url:1", Kind: "url", Label: "Profile", URL: &collection.URL{Path: "https://example.invalid/ada"}},
			{Ref: "address:1", Kind: "address", Label: "1 Example road", Address: &collection.Address{Street: text("1 Example road")}},
		},
		Links: []collection.Link{
			{From: "person:1", To: "name:1", Kind: "name"},
			{From: "person:1", To: "event:1", Kind: "event", Private: &private, Event: &collection.EventLink{Role: "Primary", Preferred: true, Order: &order}},
			{From: "family:1", To: "person:2", Kind: "child", Child: &collection.ChildLink{Father: collection.ChildRelation{Type: "Birth"}, Mother: collection.ChildRelation{Type: "Birth"}}},
			{From: "event:1", To: "place:1", Kind: "place"},
			{From: "event:1", To: "citation:1", Kind: "citation", Citation: &collection.CitationLink{Quality: 1, QualityLabel: "Example quality code"}},
			{From: "citation:1", To: "source:1", Kind: "source"},
			{From: "source:1", To: "repository:1", Kind: "repository", Repository: &collection.RepositoryLink{CallNumber: "Box 1"}},
			{From: "person:1", To: "media:1", Kind: "media", Media: &collection.MediaLink{Region: &collection.Region{Left: 10, Top: 10, Right: 50, Bottom: 50}}},
			{From: "person:1", To: "note:1", Kind: "note"},
			{From: "person:1", To: "attribute:1", Kind: "attribute"},
			{From: "person:1", To: "association:1", Kind: "association"},
			{From: "association:1", To: "person:2", Kind: "associate"},
			{From: "person:1", To: "url:1", Kind: "url"},
			{From: "person:1", To: "address:1", Kind: "address"},
		},
	}
	if change != nil {
		change(s)
	}
	if err := s.Index(); err != nil {
		t.Fatal(err)
	}
	return s
}

func typedRecord(s *collection.Snapshot, ref string) *collection.Record {
	for i := range s.Records {
		if s.Records[i].Ref == ref {
			return &s.Records[i]
		}
	}
	return nil
}

func typedLink(s *collection.Snapshot, from, kind string) *collection.Link {
	for i := range s.Links {
		if s.Links[i].From == from && s.Links[i].Kind == kind {
			return &s.Links[i]
		}
	}
	return nil
}

// comparisonViews returns what source comparison and content matching see of
// ref: its comparison token, compared content and content fingerprint.
func comparisonViews(t *testing.T, s *collection.Snapshot, ref string) (string, resource.Object, string) {
	t.Helper()
	p, err := comparisonOf(s, s)
	if err != nil {
		t.Fatal(err)
	}
	r, err := s.Get(ref)
	if err != nil {
		t.Fatal(err)
	}
	content, err := p.content(s, *r)
	if err != nil {
		t.Fatal(err)
	}
	fingerprint, err := newContentFingerprinter(t.Context(), s).content(*r)
	if err != nil {
		t.Fatal(err)
	}
	return p.token(s, ref), content, fingerprint
}

// GEDCOM and Gramps XML keep converted facts only in typed fields, so every
// typed fact must change the comparison token, compared content and content
// fingerprint of its record.
func TestTypedRecordFactsEnterSourceComparisons(t *testing.T) {
	for _, test := range []struct {
		name, ref string
		change    func(*collection.Snapshot)
		// Person content never identifies a person alone, so its
		// fingerprint holds only evidence, privacy and names.
		fingerprintUnchanged bool
	}{
		{"record privacy", "note:1", func(s *collection.Snapshot) { typedRecord(s, "note:1").Private = true }, false},
		{"person gender", "person:1", func(s *collection.Snapshot) { typedRecord(s, "person:1").Person.Gender = "male" }, true},
		{"unmapped gender", "person:1", func(s *collection.Snapshot) { typedRecord(s, "person:1").Person.GenderUnmapped = true }, true},
		{"person evidence", "person:1", func(s *collection.Snapshot) { typedRecord(s, "person:1").Evidence[0].Text = "Other note" }, false},
		{"person privacy", "person:1", func(s *collection.Snapshot) { typedRecord(s, "person:1").Private = true }, false},
		{"name", "name:1", func(s *collection.Snapshot) { typedRecord(s, "name:1").Name.Given = "Adah" }, false},
		{"event description", "event:1", func(s *collection.Snapshot) { typedRecord(s, "event:1").Event.Description = "Born abroad" }, false},
		{"place", "place:1", func(s *collection.Snapshot) { typedRecord(s, "place:1").Place.Latitude = "45.5" }, false},
		{"citation confidence", "citation:1", func(s *collection.Snapshot) { typedRecord(s, "citation:1").Citation.Confidence = nil }, false},
		{"citation evidence", "citation:1", func(s *collection.Snapshot) { typedRecord(s, "citation:1").Evidence = nil }, false},
		{"repository urls", "repository:1", func(s *collection.Snapshot) {
			typedRecord(s, "repository:1").Repository.URLs[0].Path = "mailto:archive@example.invalid"
		}, false},
		{"repository type", "repository:1", func(s *collection.Snapshot) { typedRecord(s, "repository:1").Repository.Type = "Library" }, false},
		{"family type", "family:1", func(s *collection.Snapshot) {
			typedRecord(s, "family:1").Family = &collection.Family{Type: "Civil Union"}
		}, false},
		{"repository address", "repository:1", func(s *collection.Snapshot) { typedRecord(s, "repository:1").Address.City = nil }, false},
		{"media file", "media:1", func(s *collection.Snapshot) { typedRecord(s, "media:1").Media.File = "other.jpg" }, false},
		{"media checksum", "media:1", func(s *collection.Snapshot) { typedRecord(s, "media:1").Media.Checksum = "0123456789abcdef" }, false},
		{"media MIME", "media:1", func(s *collection.Snapshot) { typedRecord(s, "media:1").Media.MIME = "image/png" }, false},
		{"note text", "note:1", func(s *collection.Snapshot) { typedRecord(s, "note:1").Note.Text = "Changed note" }, false},
		{"note type", "note:1", func(s *collection.Snapshot) { typedRecord(s, "note:1").Note.Type = "General" }, false},
		{"attribute", "attribute:1", func(s *collection.Snapshot) { typedRecord(s, "attribute:1").Attribute.Value = "Spinner" }, false},
		{"association", "association:1", func(s *collection.Snapshot) { typedRecord(s, "association:1").Association.Relationship = "Godfather" }, false},
		{"url path", "url:1", func(s *collection.Snapshot) { typedRecord(s, "url:1").URL.Path = "https://example.invalid/other" }, false},
		{"url type", "url:1", func(s *collection.Snapshot) { typedRecord(s, "url:1").URL.Type = "Web Search" }, false},
		{"address", "address:1", func(s *collection.Snapshot) { typedRecord(s, "address:1").Address.Phone = new("555-0100") }, false},
	} {
		beforeToken, beforeContent, beforeFingerprint := comparisonViews(t, typedSnapshot(t, nil), test.ref)
		afterToken, afterContent, afterFingerprint := comparisonViews(t, typedSnapshot(t, test.change), test.ref)
		if beforeToken == afterToken || reflect.DeepEqual(beforeContent, afterContent) {
			t.Errorf("%s: comparison token or content ignored the typed fact", test.name)
		}
		if beforeFingerprint == "" || (beforeFingerprint == afterFingerprint) != test.fingerprintUnchanged {
			t.Errorf("%s: content fingerprint %q -> %q", test.name, beforeFingerprint, afterFingerprint)
		}
	}
}

// A person's fingerprint hashes each whole typed name, so no name part can be
// left out by a hand-picked field list.
func TestPersonFingerprintHashesWholeNames(t *testing.T) {
	_, _, before := comparisonViews(t, typedSnapshot(t, nil), "person:1")
	for name, change := range map[string]func(*collection.Name){
		"surname prefix": func(n *collection.Name) { n.SurnamePrefix = "van" },
		"type":           func(n *collection.Name) { n.Type = "Married Name" },
		"primary":        func(n *collection.Name) { n.Primary = false },
		"note":           func(n *collection.Name) { n.Note = "Spelling from register" },
	} {
		_, _, after := comparisonViews(t, typedSnapshot(t, func(s *collection.Snapshot) { change(typedRecord(s, "name:1").Name) }), "person:1")
		if before == after {
			t.Errorf("person fingerprint ignored the name %s", name)
		}
	}
	_, _, after := comparisonViews(t, typedSnapshot(t, func(s *collection.Snapshot) { typedRecord(s, "name:1").Private = true }), "person:1")
	if before == after {
		t.Error("person fingerprint ignored name privacy")
	}
}

// Typed link metadata is reference content: it changes the compared content of
// the link's owner.
func TestTypedLinkFactsEnterOwnerContent(t *testing.T) {
	for _, test := range []struct {
		name, owner string
		change      func(*collection.Snapshot)
	}{
		{"link privacy", "person:1", func(s *collection.Snapshot) { *typedLink(s, "person:1", "event").Private = true }},
		{"event role", "person:1", func(s *collection.Snapshot) { typedLink(s, "person:1", "event").Event.Role = "Witness" }},
		{"event preference", "person:1", func(s *collection.Snapshot) { typedLink(s, "person:1", "event").Event.Preferred = false }},
		{"event order", "person:1", func(s *collection.Snapshot) { *typedLink(s, "person:1", "event").Event.Order = 1 }},
		{"child relationship", "family:1", func(s *collection.Snapshot) { typedLink(s, "family:1", "child").Child.Mother.Type = "Adopted" }},
		{"unmapped child relationship", "family:1", func(s *collection.Snapshot) { typedLink(s, "family:1", "child").Child.Father.Unmapped = true }},
		{"media region", "person:1", func(s *collection.Snapshot) { typedLink(s, "person:1", "media").Media.Region = nil }},
		{"citation quality", "event:1", func(s *collection.Snapshot) { typedLink(s, "event:1", "citation").Citation.Quality = 3 }},
		{"repository call number", "source:1", func(s *collection.Snapshot) { typedLink(s, "source:1", "repository").Repository.CallNumber = "Box 2" }},
		{"repository details", "source:1", func(s *collection.Snapshot) { typedLink(s, "source:1", "repository").Repository.Details = "Shelf 3" }},
	} {
		_, before, _ := comparisonViews(t, typedSnapshot(t, nil), test.owner)
		_, after, _ := comparisonViews(t, typedSnapshot(t, test.change), test.owner)
		if reflect.DeepEqual(before, after) {
			t.Errorf("%s: owner content ignored the typed link fact", test.name)
		}
	}
}

// A media folder is where the source stores a file, not content, as the
// native folder column is skipped.
func TestMediaFolderIsNotComparedContent(t *testing.T) {
	beforeToken, beforeContent, beforeFingerprint := comparisonViews(t, typedSnapshot(t, nil), "media:1")
	afterToken, afterContent, afterFingerprint := comparisonViews(t, typedSnapshot(t, func(s *collection.Snapshot) { typedRecord(s, "media:1").Media.Folder = "moved" }), "media:1")
	if beforeToken != afterToken || !reflect.DeepEqual(beforeContent, afterContent) || beforeFingerprint != afterFingerprint {
		t.Fatal("moving a media folder changed its compared content")
	}
}
