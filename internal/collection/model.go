// Package collection models local genealogy snapshots independently of Gramps.
package collection

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/Loufe/grmps/internal/identity"
	"github.com/Loufe/grmps/internal/jsoninput"
)

// SnapshotVersion describes the raw-source snapshot envelope. BundleVersion
// additionally binds interpreted ownership semantics used by import/review.
const SnapshotVersion = 5
const BundleVersion = 6

type Origin struct {
	Format string `json:"format"`
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

// Row holds one table row or record's native source. RootsMagic rows keep the
// native column names and SQLite values, with BLOBs as Blob rather than text.
// The GEDCOM and Gramps XML adapters keep only the source: a GEDCOM line range
// or the encoded Gramps XML element. The import planner reads the typed facts
// on Record and Link, never Row values.
type Row map[string]any
type Blob struct {
	Base64 string `json:"blob_base64"`
}

// UnmarshalJSON keeps SQLite-sized integers and BLOB tags intact in bundles.
func (r *Row) UnmarshalJSON(data []byte) error {
	var values map[string]any
	if err := jsoninput.Decode(data, &values); err != nil {
		return err
	}
	for key, value := range values {
		if number, ok := value.(json.Number); ok {
			if integer, err := number.Int64(); err == nil {
				values[key] = integer
			} else {
				decimal, err := number.Float64()
				if err != nil {
					return err
				}
				values[key] = decimal
			}
		}
		if object, ok := value.(map[string]any); ok && len(object) == 1 {
			if text, ok := object["blob_base64"].(string); ok {
				values[key] = Blob{Base64: text}
			}
		}
	}
	*r = values
	return nil
}

func (r Row) String(key string) string {
	s, _ := r[key].(string)
	return s
}
func (r Row) Integer(key string) int64 {
	n, _ := r[key].(int64)
	return n
}

// Text returns a text value, decoding a BLOB's bytes as text. Other values,
// and a BLOB whose encoding is invalid, are empty.
func (r Row) Text(key string) string {
	switch value := r[key].(type) {
	case string:
		return value
	case Blob:
		if data, err := base64.StdEncoding.DecodeString(value.Base64); err == nil {
			return string(data)
		}
	}
	return ""
}

type SchemaEntry struct {
	Type  string  `json:"type"`
	Name  string  `json:"name"`
	Table string  `json:"table"`
	SQL   *string `json:"sql"`
}
type Table struct {
	Name    string   `json:"name"`
	Columns []string `json:"columns"`
	Rows    []Row    `json:"rows"`
}
type Identity struct {
	identity.ExternalIdentity
	Raw Row `json:"raw"`
}
type Field struct {
	Name  string `json:"name" xml:"Name"`
	Value string `json:"value" xml:"Value"`
}
type Record struct {
	Ref   string `json:"ref"`
	Kind  string `json:"kind"`
	Label string `json:"label"`
	Raw   Row    `json:"raw"`
	// Private is the record's own privacy.
	Private     bool         `json:"private,omitempty"`
	Name        *Name        `json:"name,omitempty"`
	Person      *Person      `json:"person,omitempty"`
	Event       *Event       `json:"event,omitempty"`
	Place       *Place       `json:"place,omitempty"`
	Address     *Address     `json:"address,omitempty"`
	Family      *Family      `json:"family,omitempty"`
	Repository  *Repository  `json:"repository,omitempty"`
	Citation    *Citation    `json:"citation,omitempty"`
	Media       *Media       `json:"media,omitempty"`
	Note        *Note        `json:"note,omitempty"`
	Attribute   *Attribute   `json:"attribute,omitempty"`
	Association *Association `json:"association,omitempty"`
	URL         *URL         `json:"url,omitempty"`
	Date        *Date        `json:"date,omitempty"`
	Fields      []Field      `json:"fields,omitempty"`
	// Evidence lists literal source text the import keeps in evidence notes.
	Evidence   []EvidenceText `json:"evidence,omitempty"`
	Identities []Identity     `json:"identities,omitempty"`
}

// Name is the format-neutral person name every name record carries. Each
// adapter decodes it from its native source, which stays in Raw. Type is a
// Gramps name type string: a standard one such as "Married Name", a custom
// type, or empty for the Gramps default.
type Name struct {
	Given         string `json:"given"`
	Surname       string `json:"surname"`
	SurnamePrefix string `json:"surname_prefix,omitempty"`
	Title         string `json:"title,omitempty"`
	Suffix        string `json:"suffix,omitempty"`
	Nickname      string `json:"nickname,omitempty"`
	Type          string `json:"type,omitempty"`
	Note          string `json:"note,omitempty"`
	Primary       bool   `json:"primary,omitempty"`
}

// Person holds the typed facts every person record carries. Gender is a
// Gramps gender name: "female", "male" or "unknown". GenderUnmapped marks a
// native gender code with no Gramps equivalent, imported as unknown after
// review.
type Person struct {
	Gender         string `json:"gender"`
	GenderUnmapped bool   `json:"gender_unmapped,omitempty"`
}

// Event holds the typed facts every event record carries; Description is the
// Gramps event description.
type Event struct {
	Description string `json:"description,omitempty"`
}

// Citation holds the typed facts every citation record carries. Confidence
// is a Gramps confidence level from 0 (very low) to 4 (very high), nil when
// the source expresses none.
type Citation struct {
	Confidence *int64 `json:"confidence,omitempty"`
}

// Media holds the original file every media record names, as the source
// stores it: File is the file name or path, Folder a directory the source
// stores separately, and Checksum and MIME the checksum and media type the
// source records for the file, if any. The recorded checksum is compared
// content; it is never taken as proof of the original's bytes.
type Media struct {
	File     string `json:"file"`
	Folder   string `json:"folder,omitempty"`
	Checksum string `json:"checksum,omitempty"`
	MIME     string `json:"mime,omitempty"`
}

// Note is the content every note record carries. Type is a Gramps note type,
// empty for the default.
type Note struct {
	Text string `json:"text"`
	Type string `json:"type,omitempty"`
}

// Attribute is the Gramps attribute every attribute record carries.
type Attribute struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}

// Association is the Gramps person reference every association record
// carries; Relationship is its relationship description.
type Association struct {
	Relationship string `json:"relationship"`
}

// URL is a Gramps URL. Every url record carries one; Type is a Gramps URL
// type, empty for the default.
type URL struct {
	Path string `json:"path"`
	Type string `json:"type,omitempty"`
}

// Family holds the typed facts a family's source states. Type is a Gramps
// family relationship type, such as "Married" or a custom type; a family
// whose source states none has no Family.
type Family struct {
	Type string `json:"type"`
}

// Repository holds a repository's typed facts beyond its name and address:
// its Gramps repository type, empty when the source states none, the URLs its
// source stores as repository fields rather than url records, and the fields
// listed unconverted on its Address that the repository record converts
// itself. An owner using the repository's address as its own keeps only the
// address, so for it every unconverted field is lost.
type Repository struct {
	Type      string   `json:"type,omitempty"`
	URLs      []URL    `json:"urls,omitempty"`
	Converted []string `json:"converted,omitempty"`
}

// Unconverted returns the entries of a repository's address that the
// repository record cannot hold either: the address's unconverted fields
// without those the repository converts itself.
func (r *Repository) Unconverted(address *Address) []Unconverted {
	lost := []Unconverted{}
	for _, u := range address.Unconverted {
		if fields := slices.DeleteFunc(slices.Clone(u.Fields), func(field string) bool { return slices.Contains(r.Converted, field) }); len(fields) > 0 {
			lost = append(lost, Unconverted{Fields: fields, Reason: u.Reason})
		}
	}
	return lost
}

// EvidenceText is a literal source passage, such as a transcription or a
// native note or comment field, with the label the source gives it.
type EvidenceText struct {
	Label string `json:"label"`
	Text  string `json:"text"`
}

// NameLabel joins the given name, surname prefix, surname and suffix for
// display and matching; titles are omitted.
func NameLabel(n *Name) string {
	parts := []string{}
	for _, part := range []string{n.Given, n.SurnamePrefix, n.Surname, n.Suffix} {
		if part = strings.TrimSpace(part); part != "" {
			parts = append(parts, part)
		}
	}
	return strings.Join(parts, " ")
}

// Place is the format-neutral place every place record carries; the record's
// Label is its title. Type is a Gramps place type string, empty for the
// Gramps default. Latitude and Longitude are the Gramps coordinate strings,
// empty when the source has none.
type Place struct {
	Name        string        `json:"name"`
	Type        string        `json:"type,omitempty"`
	Latitude    string        `json:"latitude,omitempty"`
	Longitude   string        `json:"longitude,omitempty"`
	Unconverted []Unconverted `json:"unconverted,omitempty"`
}

// Address is the format-neutral postal address every address record carries,
// in Gramps address fields; repositories may carry one too. A nil field is one
// the adapter does not convert from its source, so only the other fields
// decide whether an existing Gramps address is the same one.
type Address struct {
	Street      *string       `json:"street,omitempty"`
	Locality    *string       `json:"locality,omitempty"`
	City        *string       `json:"city,omitempty"`
	State       *string       `json:"state,omitempty"`
	Postal      *string       `json:"postal,omitempty"`
	Country     *string       `json:"country,omitempty"`
	Phone       *string       `json:"phone,omitempty"`
	Unconverted []Unconverted `json:"unconverted,omitempty"`
}

// Values returns the expressed fields keyed by Gramps address field names.
func (a *Address) Values() map[string]string {
	values := map[string]string{}
	for key, value := range map[string]*string{"street": a.Street, "locality": a.Locality, "city": a.City, "state": a.State, "postal": a.Postal, "country": a.Country, "phone": a.Phone} {
		if value != nil {
			values[key] = *value
		}
	}
	return values
}

// Unconverted names native source fields of a typed value that Gramps cannot
// hold, and why. Their content stays in the native source; the import planner
// reports each entry for review.
type Unconverted struct {
	Fields []string `json:"fields"`
	Reason string   `json:"reason"`
}

// Link metadata is retained on the reference rather than flattened onto nodes.
// Raw holds a RootsMagic link row's native columns; the typed fields hold the
// reference facts the import converts.
type Link struct {
	From string `json:"from"`
	To   string `json:"to"`
	Kind string `json:"kind"`
	Raw  Row    `json:"raw,omitempty"`
	// Private is the reference's own privacy, nil where the source does not
	// express it.
	Private    *bool           `json:"private,omitempty"`
	Event      *EventLink      `json:"event,omitempty"`
	Child      *ChildLink      `json:"child,omitempty"`
	Media      *MediaLink      `json:"media,omitempty"`
	Citation   *CitationLink   `json:"citation,omitempty"`
	Repository *RepositoryLink `json:"repository,omitempty"`
}

// EventLink is an event reference's participation. Role is the exact source
// role; Preferred marks the owner's selected vital event of its type. Order is
// the reference's position among its owner's event references, where the
// source format orders them explicitly.
type EventLink struct {
	Role      string `json:"role"`
	Preferred bool   `json:"preferred,omitempty"`
	Order     *int   `json:"order,omitempty"`
}

// ChildLink is a child reference's relationship to the family's father and
// mother.
type ChildLink struct {
	Father ChildRelation `json:"father"`
	Mother ChildRelation `json:"mother"`
}

// ChildRelation is a Gramps child reference type. Unmapped marks a custom
// type standing for a native code with no known meaning.
type ChildRelation struct {
	Type     string `json:"type"`
	Unmapped bool   `json:"unmapped,omitempty"`
}

// MediaLink is a media reference's metadata; Region is the referenced
// rectangle, nil for the whole image.
type MediaLink struct {
	Region *Region `json:"region,omitempty"`
}

// Region is a Gramps media reference rectangle's corners.
type Region struct {
	Left   int64 `json:"left"`
	Top    int64 `json:"top"`
	Right  int64 `json:"right"`
	Bottom int64 `json:"bottom"`
}

// CitationLink is a citation reference's metadata. Quality is a native
// assessment code the source stores on the reference, which Gramps
// confidence does not represent; zero when there is none. QualityLabel names
// the code, with its source format, in the evidence note that keeps it.
type CitationLink struct {
	Quality      int64  `json:"quality,omitempty"`
	QualityLabel string `json:"quality_label,omitempty"`
}

// RepositoryLink is a source's repository reference: the Gramps call number
// and media type, and source details that become evidence.
type RepositoryLink struct {
	CallNumber string `json:"call_number,omitempty"`
	MediaType  string `json:"media_type,omitempty"`
	Details    string `json:"details,omitempty"`
}
type Diagnostic struct {
	Severity string `json:"severity"`
	Code     string `json:"code"`
	Table    string `json:"table,omitempty"`
	Ref      string `json:"ref,omitempty"`
	Message  string `json:"message"`
}
type MediaFile struct {
	NativeChecksum string   `json:"native_checksum,omitempty"`
	Ref            string   `json:"ref"`
	StoredPath     string   `json:"stored_path"`
	Status         string   `json:"status"`
	Candidates     []string `json:"candidates"`
	Path           string   `json:"path,omitempty"`
	Bytes          int64    `json:"bytes,omitempty"`
	SHA256         string   `json:"sha256,omitempty"`
	MIME           string   `json:"mime,omitempty"`
}

// Snapshot retains raw tables and an interpreted graph. Complete describes the
// graph, not fitness for import: decoded native dates still need conversion.
type Snapshot struct {
	Version     int           `json:"version"`
	Origin      Origin        `json:"origin"`
	Schema      []SchemaEntry `json:"schema"`
	Tables      []Table       `json:"tables"`
	Records     []Record      `json:"records"`
	Links       []Link        `json:"links"`
	MediaRoot   string        `json:"media_root,omitempty"`
	Media       []MediaFile   `json:"media"`
	Diagnostics []Diagnostic  `json:"diagnostics"`
	Complete    bool          `json:"complete"`
	byRef       map[string]int
	outgoing    map[string][]int
	incoming    map[string][]int
	mediaByRef  map[string]int
}

func Ref(kind string, id int64) string { return kind + ":" + strconv.FormatInt(id, 10) }

// Index validates references and builds immutable query indexes after decoding.
func (s *Snapshot) Index() error {
	s.byRef = make(map[string]int, len(s.Records))
	s.outgoing = make(map[string][]int)
	s.incoming = make(map[string][]int)
	for i, r := range s.Records {
		if r.Ref == "" || r.Kind == "" {
			return fmt.Errorf("record has no typed identity")
		}
		// A duplicate's typed facts may have gone to the first record, so
		// report the duplicate before validating them.
		if _, exists := s.byRef[r.Ref]; exists {
			return fmt.Errorf("duplicate source reference %s", r.Ref)
		}
		if err := r.validateTyped(); err != nil {
			return err
		}
		s.byRef[r.Ref] = i
	}
	for i, l := range s.Links {
		if err := l.validateTyped(); err != nil {
			return err
		}
		s.outgoing[l.From] = append(s.outgoing[l.From], i)
		s.incoming[l.To] = append(s.incoming[l.To], i)
		if target, exists := s.byRef[l.To]; exists {
			if r := &s.Records[target]; !typedTarget(l.Kind, r.Kind) {
				return fmt.Errorf("%s link %s -> %s refers to a %s record", l.Kind, l.From, l.To, r.Kind)
			} else if l.Kind == "address" && r.Address == nil {
				return fmt.Errorf("address link %s -> %s refers to a %s record without an address", l.From, l.To, r.Kind)
			}
		}
		for _, ref := range []string{l.From, l.To} {
			if _, exists := s.byRef[ref]; !exists {
				s.report(Diagnostic{Severity: "error", Code: "missing_reference", Ref: ref, Message: fmt.Sprintf("%s link %s -> %s refers to a missing record", l.Kind, l.From, l.To)})
			}
		}
	}
	return nil
}

// validateTyped checks that a record carries the typed fields of its kind and
// no others. Repositories may carry a postal address.
func (r *Record) validateTyped() error {
	for _, typed := range []struct {
		field                      string
		present, allowed, required bool
	}{
		{"name", r.Name != nil, r.Kind == "name", r.Kind == "name"},
		{"person", r.Person != nil, r.Kind == "person", r.Kind == "person"},
		{"event", r.Event != nil, r.Kind == "event", r.Kind == "event"},
		{"place", r.Place != nil, r.Kind == "place", r.Kind == "place"},
		{"address", r.Address != nil, r.Kind == "address" || r.Kind == "repository", r.Kind == "address"},
		{"family", r.Family != nil, r.Kind == "family", false},
		{"repository", r.Repository != nil, r.Kind == "repository", false},
		{"citation", r.Citation != nil, r.Kind == "citation", r.Kind == "citation"},
		{"media", r.Media != nil, r.Kind == "media", r.Kind == "media"},
		{"note", r.Note != nil, r.Kind == "note", r.Kind == "note"},
		{"attribute", r.Attribute != nil, r.Kind == "attribute", r.Kind == "attribute"},
		{"association", r.Association != nil, r.Kind == "association", r.Kind == "association"},
		{"url", r.URL != nil, r.Kind == "url", r.Kind == "url"},
	} {
		if typed.present && !typed.allowed {
			return fmt.Errorf("%s record %s has a typed %s", r.Kind, r.Ref, typed.field)
		}
		if !typed.present && typed.required {
			return fmt.Errorf("%s record %s has no typed %s", r.Kind, r.Ref, typed.field)
		}
	}
	return nil
}

// linkTargets lists the record kinds that links of an owned, event or family
// member kind may refer to, so following the link always reaches the
// target's typed facts. A RootsMagic address link may name a repository's
// address, which the repository must then carry.
var linkTargets = map[string][]string{
	"name": {"name"}, "address": {"address", "repository"}, "attribute": {"attribute"}, "association": {"association"}, "url": {"url"},
	"event": {"event"}, "father": {"person"}, "mother": {"person"}, "child": {"person"},
}

func typedTarget(kind, target string) bool {
	kinds, constrained := linkTargets[kind]
	return !constrained || slices.Contains(kinds, target)
}

// validateTyped checks that a link carries only the typed metadata of its
// kind, and a quality code its label. Links without typed metadata keep the
// native defaults.
func (l *Link) validateTyped() error {
	for _, typed := range []struct {
		field, kind string
		present     bool
	}{
		{"event", "event", l.Event != nil}, {"child", "child", l.Child != nil}, {"media", "media", l.Media != nil},
		{"citation", "citation", l.Citation != nil}, {"repository", "repository", l.Repository != nil},
	} {
		if typed.present && l.Kind != typed.kind {
			return fmt.Errorf("%s link %s -> %s has typed %s metadata", l.Kind, l.From, l.To, typed.field)
		}
	}
	if l.Citation != nil && l.Citation.Quality != 0 && l.Citation.QualityLabel == "" {
		return fmt.Errorf("citation link %s -> %s has a quality code without a label", l.From, l.To)
	}
	return nil
}
func (s *Snapshot) Get(ref string) (*Record, error) {
	i, exists := s.byRef[ref]
	if !exists {
		return nil, fmt.Errorf("source record %q not found; use collection people to discover person references", ref)
	}
	return &s.Records[i], nil
}

// MediaFile returns the original-file manifest for a media record. Readers
// append manifests after indexing records, so the index follows Media's length.
func (s *Snapshot) MediaFile(ref string) (MediaFile, bool) {
	if len(s.mediaByRef) != len(s.Media) {
		s.mediaByRef = make(map[string]int, len(s.Media))
		for i := len(s.Media) - 1; i >= 0; i-- {
			s.mediaByRef[s.Media[i].Ref] = i
		}
	}
	i, ok := s.mediaByRef[ref]
	if !ok {
		return MediaFile{}, false
	}
	return s.Media[i], true
}
func (s *Snapshot) Outgoing(ref string) []Link { return s.linksAt(s.outgoing[ref]) }

// Names returns the name records linked from ref in link order, skipping
// name links to missing records.
func (s *Snapshot) Names(ref string) []*Record {
	names := []*Record{}
	for _, l := range s.Outgoing(ref) {
		if r, err := s.Get(l.To); l.Kind == "name" && err == nil {
			names = append(names, r)
		}
	}
	return names
}
func (s *Snapshot) Incoming(ref string) []Link { return s.linksAt(s.incoming[ref]) }
func (s *Snapshot) linksAt(indices []int) []Link {
	result := make([]Link, 0, len(indices))
	for _, i := range indices {
		result = append(result, s.Links[i])
	}
	return result
}

// FileSummary is a file read: its origin, how many records of each kind and rows of each table it holds, how many people carry an external identity, the media files checked and their status, and its diagnostics and completeness.
type FileSummary struct {
	Origin                     Origin         `json:"origin"`
	Counts                     map[string]int `json:"counts"`
	TableCounts                map[string]int `json:"table_counts"`
	PeopleWithExternalIdentity int            `json:"people_with_external_identity"`
	MediaRoot                  string         `json:"media_root"`
	MediaChecked               bool           `json:"media_checked"`
	MediaStatus                map[string]int `json:"media_status"`
	Diagnostics                []Diagnostic   `json:"diagnostics"`
	Complete                   bool           `json:"complete"`
}

func (s *Snapshot) Summary() FileSummary {
	counts := make(map[string]int)
	tables := make(map[string]int)
	media := make(map[string]int)
	identities := 0
	for _, r := range s.Records {
		counts[r.Kind]++
		if r.Kind == "person" && len(r.Identities) > 0 {
			identities++
		}
	}
	for _, t := range s.Tables {
		tables[t.Name] = len(t.Rows)
	}
	for _, m := range s.Media {
		media[m.Status]++
	}
	return FileSummary{Origin: s.Origin, Counts: counts, TableCounts: tables, PeopleWithExternalIdentity: identities, MediaRoot: s.MediaRoot,
		MediaChecked: s.MediaRoot != "", MediaStatus: media, Diagnostics: s.Diagnostics, Complete: s.Complete}
}
