package rootsmagic

import (
	"fmt"
	"strings"

	"github.com/Loufe/grmps/internal/collection"
)

// decodeTyped fills a record's typed facts from its native row, which stays
// in Raw unchanged.
func decodeTyped(b *collection.Builder, r *collection.Record, row collection.Row) {
	switch r.Kind {
	case "name":
		r.Name = decodeName(b, row, r.Ref)
		r.Label = collection.NameLabel(r.Name)
	case "person":
		r.Person = decodePerson(row)
	case "event":
		r.Event = &collection.Event{Description: row.Text("Details")}
	case "place":
		r.Place = decodePlace(row)
	case "address":
		r.Address = decodeAddress(row)
	case "repository":
		r.Address = decodeAddress(row)
		r.Repository = decodeRepository(row)
	case "citation":
		r.Citation = &collection.Citation{}
	case "media":
		r.Media = &collection.Media{File: row.String("MediaFile"), Folder: row.String("MediaPath")}
	case "url":
		r.URL = &collection.URL{Path: row.String("URL")}
	}
	r.Evidence = evidence(r.Kind, row)
}

// genders maps PersonTable.Sex codes to Gramps gender names.
var genders = map[int64]string{0: "male", 1: "female", 2: "unknown"}

func decodePerson(row collection.Row) *collection.Person {
	gender, known := genders[row.Integer("Sex")]
	if !known {
		return &collection.Person{Gender: "unknown", GenderUnmapped: true}
	}
	return &collection.Person{Gender: gender}
}

// evidence returns a record's native note, transcription, comment and
// description columns, in that order. Source templates keep their description
// and citation formats instead. Name notes are typed and mailing-address notes
// are reported unconverted, so neither repeats here; a repository's contact
// columns follow as its details.
func evidence(kind string, row collection.Row) []collection.EvidenceText {
	columns := []string{"Note", "ActualText", "Comments", "Description"}
	switch kind {
	case "name", "address":
		return nil
	case "source_template":
		columns = []string{"Description", "Footnote", "ShortFootnote", "Bibliography"}
	}
	var texts []collection.EvidenceText
	for _, column := range columns {
		if value := row.Text(column); value != "" {
			texts = append(texts, collection.EvidenceText{Label: column, Text: value})
		}
	}
	if kind == "repository" {
		if details := repositoryDetails(row); details != "" {
			texts = append(texts, collection.EvidenceText{Label: "RootsMagic repository details", Text: details})
		}
	}
	return texts
}

// repositoryDetails lists a repository's AddressTable contact columns, which
// keep their native form beside the converted address and URLs.
func repositoryDetails(row collection.Row) string {
	fields := []string{}
	for _, key := range []string{"Street1", "Street2", "City", "State", "Zip", "Country", "Phone1", "Phone2", "Fax", "Email", "URL"} {
		if value := row.String(key); value != "" {
			fields = append(fields, key+": "+value)
		}
	}
	for _, key := range []string{"Latitude", "Longitude"} {
		if value := addressCoordinate(row, key); value != "" {
			fields = append(fields, key+": "+value)
		}
	}
	return strings.Join(fields, "\n")
}

// repositoryColumns are the AddressTable columns a repository converts
// itself: its name, its web address and e-mail as URLs, and its note as
// evidence.
var repositoryColumns = []string{"Name", "Email", "URL", "Note"}

// decodeRepository converts a repository's web address and e-mail into
// Gramps repository URLs.
func decodeRepository(row collection.Row) *collection.Repository {
	repository := &collection.Repository{Converted: repositoryColumns}
	if value := row.String("URL"); value != "" {
		repository.URLs = append(repository.URLs, collection.URL{Path: value, Type: "Web Home"})
	}
	if value := row.String("Email"); value != "" {
		repository.URLs = append(repository.URLs, collection.URL{Path: "mailto:" + value, Type: "E-mail"})
	}
	return repository
}

// nativeLink keeps a link table row as the link's Raw and decodes its
// reference privacy, when the row has the column, and its kind's metadata.
func nativeLink(l collection.Link, row collection.Row) collection.Link {
	if row == nil {
		return l
	}
	l.Raw = row
	if _, supplied := row["IsPrivate"]; supplied {
		private := row.Integer("IsPrivate") != 0
		l.Private = &private
	}
	switch l.Kind {
	case "child":
		l.Child = &collection.ChildLink{Father: childRelation(row.Integer("RelFather")), Mother: childRelation(row.Integer("RelMother"))}
	case "citation":
		l.Citation = &collection.CitationLink{Quality: row.Integer("Quality"), QualityLabel: "RootsMagic citation association quality code"}
	case "media":
		l.Media = &collection.MediaLink{Region: mediaRegion(row)}
	case "repository":
		l.Repository = &collection.RepositoryLink{CallNumber: row.String("CallNumber"), MediaType: row.String("MediaType"), Details: row.String("Details")}
	}
	return l
}

// childRelation maps a ChildTable relationship code. Code 0 is a birth
// relationship; other codes keep a custom type naming the code.
func childRelation(code int64) collection.ChildRelation {
	if code == 0 {
		return collection.ChildRelation{Type: "Birth"}
	}
	return collection.ChildRelation{Type: fmt.Sprintf("RootsMagic relationship %d", code), Unmapped: true}
}

// mediaRegion reads a MediaLinkTable rectangle. A row without RectLeft, or
// whose right edge is not beyond its left, references the whole image; a
// missing right or bottom edge is the image's far edge.
func mediaRegion(row collection.Row) *collection.Region {
	if _, ok := row["RectLeft"]; !ok || row.Integer("RectRight") <= row.Integer("RectLeft") {
		return nil
	}
	region := &collection.Region{Left: row.Integer("RectLeft"), Top: row.Integer("RectTop"), Right: row.Integer("RectRight"), Bottom: row.Integer("RectBottom")}
	if row["RectRight"] == nil {
		region.Right = 100
	}
	if row["RectBottom"] == nil {
		region.Bottom = 100
	}
	return region
}
