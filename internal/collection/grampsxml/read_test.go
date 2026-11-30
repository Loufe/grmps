package grampsxml

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

// fixture is a synthetic Gramps XML export.
const fixture = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE database PUBLIC "-//Gramps//DTD Gramps XML 1.7.2//EN" "http://gramps-project.org/xml/1.7.2/grampsxml.dtd">
<database xmlns="http://gramps-project.org/xml/1.7.2/">
  <header><created date="2026-01-01" version="6.0.8"/><mediapath>media</mediapath></header>
  <tags><tag handle="_t1" change="1" name="Synthetic" color="#000000000000" priority="0"/></tags>
  <events>
    <event handle="_e1" change="1" id="E0001">
      <type>Birth</type>
      <dateval val="1880-01-01" type="about"/>
      <place hlink="_pl1"/>
      <description>Birth of Alice Example</description>
      <citationref hlink="_c1"/>
    </event>
    <event handle="_e2" change="1" id="E0002">
      <type>Marriage</type>
      <daterange start="1878" stop="1879" quality="estimated"/>
      <attribute type="Witness" value="Example witness"><noteref hlink="_n1"/></attribute>
    </event>
    <event handle="_e3" change="1" id="E0003">
      <type>Birth</type>
      <dateval val="1700-03-01" dualdated="1"/>
    </event>
  </events>
  <people>
    <person handle="_p1" change="1" id="I0001">
      <gender>F</gender>
      <name type="Birth Name">
        <first>Alice</first>
        <call>Al</call>
        <surname>Example</surname>
        <citationref hlink="_c1"/>
      </name>
      <name alt="1" type="Married Name"><first>Alice</first><surname prefix="van">Sample</surname></name>
      <eventref hlink="_e1" role="Primary"/>
      <eventref hlink="_e3" role="Witness"><attribute type="Age" value="30"/></eventref>
      <objref hlink="_m1" priv="1"><region corner1_x="10" corner1_y="20" corner2_x="60" corner2_y="80"/></objref>
      <address priv="1"><dateval val="1901"/><street>2 Example Lane</street><city>Example town</city><postal>00001</postal><citationref hlink="_c1"/></address>
      <attribute type="FamilySearch ID" value="test-123"/>
      <attribute type="Occupation" value="Weaver" priv="1"><citationref hlink="_c1"/></attribute>
      <url href="https://example.org/alice" type="Web Home" description="Profile"/>
      <childof hlink="_f1"/>
      <personref hlink="_p3" rel="Godmother"><citationref hlink="_c1"/></personref>
      <noteref hlink="_n1"/>
      <tagref hlink="_t1"/>
      <futuretag value="kept"/>
    </person>
    <person handle="_p2" change="1" id="I0002"><gender>M</gender><name><first>Pat</first><surname>Example</surname></name><parentin hlink="_f1"/></person>
    <person handle="_p3" change="1" id="I0003"><gender>U</gender><name><first>Jo</first><surname>Example</surname></name></person>
  </people>
  <families>
    <family handle="_f1" change="1" id="F0001">
      <rel type="Married"/>
      <father hlink="_p2"/>
      <mother hlink="_p3"/>
      <eventref hlink="_e2"/>
      <childref hlink="_p1" mrel="Adopted"/>
      <attribute type="Number of Children" value="1"/>
    </family>
  </families>
  <citations>
    <citation handle="_c1" change="1" id="C0001">
      <page>Entry 42</page>
      <confidence>3</confidence>
      <sourceref hlink="_s1"/>
    </citation>
  </citations>
  <sources>
    <source handle="_s1" change="1" id="S0001">
      <stitle>Example register</stitle>
      <sauthor>Example parish</sauthor>
      <reporef hlink="_r1" callno="Book 8" medium="Book"/>
    </source>
  </sources>
  <places>
    <placeobj handle="_pl1" change="1" id="P0001" type="Town">
      <pname value="Example town"/>
      <coord long="-73.5" lat="45.5"/>
      <placeref hlink="_pl2"/>
    </placeobj>
    <placeobj handle="_pl2" change="1" id="P0002" type="Country"><pname value="Example country"/></placeobj>
  </places>
  <objects>
    <object handle="_m1" change="1" id="O0001">
      <file src="scans/page.txt" mime="text/plain" checksum="0123" description="Register scan"/>
    </object>
  </objects>
  <repositories>
    <repository handle="_r1" change="1" id="R0001">
      <rname>Example archive</rname>
      <type>Archive</type>
      <address><street>1 Example Road</street><city>Example town</city><postal>00000</postal></address>
    </repository>
  </repositories>
  <notes>
    <note handle="_n1" change="1" id="N0001" type="Transcript">
      <text>  Line one
Line two &amp; more</text>
    </note>
  </notes>
</database>
`

func write(t *testing.T, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func gzipped(t *testing.T, text string) []byte {
	t.Helper()
	var buffer bytes.Buffer
	archive := gzip.NewWriter(&buffer)
	testcheck.Check(t).Result(archive.Write([]byte(text)))
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func linked(t *testing.T, s *collection.Snapshot, owner, kind string) []collection.Link {
	t.Helper()
	links := []collection.Link{}
	for _, link := range s.Outgoing(owner) {
		if link.Kind == kind {
			links = append(links, link)
		}
	}
	return links
}

func TestReadConvertsGrampsXMLAndRetainsNativeMetadata(t *testing.T) {
	plain, err := Read(t.Context(), write(t, "tree.xml", []byte(fixture)), collection.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	packed, err := Read(t.Context(), write(t, "tree.gramps", gzipped(t, fixture)), collection.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if plain.Origin.Format != "gramps" || plain.Origin.Bytes != int64(len(fixture)) || packed.Origin.SHA256 == plain.Origin.SHA256 || !reflect.DeepEqual(plain.Records, packed.Records) || !reflect.DeepEqual(plain.Links, packed.Links) {
		t.Fatal("gzip and plain XML differ", plain.Origin, packed.Origin)
	}
	assertXMLPersonMetadata(t, plain)
	assertXMLEventsAndReferences(t, plain)
	assertXMLRepositoriesAndPlaces(t, plain)
	assertXMLEvidenceFields(t, plain)
	assertXMLDiagnostics(t, plain)
}

func TestReadRejectsUntrustedStructure(t *testing.T) {
	deep := strings.Repeat("<x>", 40) + strings.Repeat("</x>", 40)
	for name, text := range map[string]string{
		"foreign root":   `<database xmlns="http://example.org/"></database>`,
		"deep nesting":   `<database xmlns="http://gramps-project.org/xml/1.7.2/"><notes><note handle="_n">` + deep + `</note></notes></database>`,
		"trailing data":  `<database xmlns="http://gramps-project.org/xml/1.7.2/"></database><database/>`,
		"truncated":      `<database xmlns="http://gramps-project.org/xml/1.7.2/"><people><person handle="_p">`,
		"entity":         `<database xmlns="http://gramps-project.org/xml/1.7.2/"><notes><note handle="_n"><text>&undefined;</text></note></notes></database>`,
		"missing handle": `<database xmlns="http://gramps-project.org/xml/1.7.2/"><people><person id="I1"/></people></database>`,
		"duplicate":      `<database xmlns="http://gramps-project.org/xml/1.7.2/"><notes><note handle="_n"/><note handle="_n"/></notes></database>`,
	} {
		if _, err := Read(t.Context(), write(t, "bad.gramps", gzipped(t, text)), collection.ReadOptions{}); err == nil {
			t.Error(name, "accepted")
		}
	}
}

func TestReadConvertsOnlyValidFirstMediaRegion(t *testing.T) {
	region := func(x1, y1, x2, y2 string) string {
		return `<region corner1_x="` + x1 + `" corner1_y="` + y1 + `" corner2_x="` + x2 + `" corner2_y="` + y2 + `"/>`
	}
	tests := []struct {
		regions string
		want    []int64
		lost    string
	}{
		{region("0", "10", "100", "90"), []int64{0, 10, 100, 90}, ""},
		{region("10", "x", "60", "80"), nil, "objref/region"},
		{region("10", "20", "60", ""), nil, "objref/region"},
		{region("-1", "20", "60", "80"), nil, "objref/region"},
		{region("10", "20", "101", "80"), nil, "objref/region"},
		{region("60", "20", "60", "80"), nil, "objref/region"},
		{region("10", "80", "60", "20"), nil, "objref/region"},
		{region("10", "20", "60", "80") + region("0", "0", "50", "50"), []int64{10, 20, 60, 80}, "objref/region (additional)"},
		{region("10", "20", "10", "80") + region("0", "0", "50", "50"), nil, "objref/region, objref/region (additional)"},
	}
	for _, test := range tests {
		text := root + `<people><person handle="_p1"><objref hlink="_m1">` + test.regions + `</objref></person></people><objects><object handle="_m1"><file src="scan.jpg"/></object></objects></database>`
		s, err := Read(t.Context(), write(t, "tree.gramps", []byte(text)), collection.ReadOptions{})
		if err != nil {
			t.Fatal(err)
		}
		var got []int64
		if region := linked(t, s, "person:_p1", "media")[0].Media.Region; region != nil {
			got = []int64{region.Left, region.Top, region.Right, region.Bottom}
		}
		lost := ""
		for _, d := range s.Diagnostics {
			if d.Code == "unconverted" && d.Ref == "person:_p1" {
				lost = d.Message
			}
		}
		if !reflect.DeepEqual(got, test.want) || test.lost == "" && lost != "" || test.lost != "" && !strings.Contains(lost, "XML "+test.lost+" retained") {
			t.Errorf("%s: region %v, diagnostic %q; want %v, %q", test.regions, got, lost, test.want, test.lost)
		}
	}
}

func TestReadReportsUnconvertibleConfidenceAndIdentity(t *testing.T) {
	text := root + `<people><person handle="_p1"><attribute type="FamilySearch ID" value="not an id!"/></person></people><citations><citation handle="_c1"><confidence>5</confidence></citation></citations></database>`
	s, err := Read(t.Context(), write(t, "tree.gramps", []byte(text)), collection.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	diagnostics := map[string]string{}
	for _, d := range s.Diagnostics {
		diagnostics[d.Ref] = d.Message
	}
	citation, _ := s.Get("citation:_c1")
	if citation.Citation.Confidence != nil || !strings.Contains(diagnostics["citation:_c1"], "XML confidence retained") {
		t.Fatal("invalid confidence converted", citation.Raw, diagnostics)
	}
	if len(linked(t, s, "person:_p1", "attribute")) != 0 || !strings.Contains(diagnostics["person:_p1"], "attribute (invalid FamilySearch ID)") {
		t.Fatal("invalid identity attribute converted", diagnostics)
	}
}

// Unknown and absent family and repository types state no type, so they stay
// unset; a second rel element stays in the native element.
func TestReadLeavesUnstatedFamilyAndRepositoryTypesUnset(t *testing.T) {
	text := root + `<families><family handle="_f1"><rel type="Unknown"/></family><family handle="_f2"/><family handle="_f3"><rel type="Civil Union"/><rel type="Married"/></family></families>` +
		`<repositories><repository handle="_r1"><rname>Example archive</rname><type>Unknown</type></repository><repository handle="_r2"><rname>Example library</rname></repository></repositories></database>`
	s, err := Read(t.Context(), write(t, "tree.gramps", []byte(text)), collection.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{"family:_f1", "family:_f2", "repository:_r1", "repository:_r2"} {
		if r, _ := s.Get(ref); r.Family != nil || r.Repository != nil {
			t.Error(ref, "invented a type", r.Family, r.Repository)
		}
	}
	civil, _ := s.Get("family:_f3")
	if civil.Family == nil || civil.Family.Type != "Civil Union" || len(s.Diagnostics) != 1 || s.Diagnostics[0].Ref != "family:_f3" || !strings.Contains(s.Diagnostics[0].Message, "XML rel retained") {
		t.Fatal("stated family type or second rel misreported", civil.Family, s.Diagnostics)
	}
}

// A repository's urls add records of their own, so an address after them
// must still reach the repository.
func TestRepositoryAddressFollowingURLsIsConverted(t *testing.T) {
	text := root + `<repositories><repository handle="_r1" priv="1"><rname>Example archive</rname><url href="https://example.org/archive" type="Web Home"/><url href="mailto:archive@example.org" type="E-mail"/>` +
		`<address><street>1 Example Road</street><phone>555-0100</phone></address></repository></repositories></database>`
	s, err := Read(t.Context(), write(t, "tree.gramps", []byte(text)), collection.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	archive, _ := s.Get("repository:_r1")
	if archive.Address == nil || archive.Address.Values()["street"] != "1 Example Road" || archive.Address.Values()["phone"] != "555-0100" || !archive.Private || len(linked(t, s, archive.Ref, "url")) != 2 {
		t.Fatal("repository address after urls lost", archive)
	}
}

// Person addresses convert their phone, like repository addresses, and keep
// privacy on the record rather than in Raw.
func TestPersonAddressPhoneAndPrivacyAreTyped(t *testing.T) {
	text := root + `<people><person handle="_p1"><address priv="1"><street>2 Example Lane</street><phone>555-0101</phone></address></person></people>` +
		`<places><placeobj handle="_pl1" priv="1" type="Town"><pname value="Example town"/></placeobj></places></database>`
	s, err := Read(t.Context(), write(t, "tree.gramps", []byte(text)), collection.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	address, _ := s.Get(linked(t, s, "person:_p1", "address")[0].To)
	if address.Address.Values()["phone"] != "555-0101" || address.Label != "2 Example Lane" || !address.Private || len(address.Raw) != 1 {
		t.Fatal("person address phone or privacy lost", address)
	}
	place, _ := s.Get("place:_pl1")
	if !place.Private || len(place.Raw) != 1 {
		t.Fatal("place privacy not typed", place)
	}
	if !s.Complete {
		t.Fatal("converted phone reported unconverted", s.Diagnostics)
	}
}

func assertXMLPersonMetadata(t *testing.T, s *collection.Snapshot) {
	t.Helper()
	person, err := s.Get("person:_p1")
	if err != nil || person.Label != "Alice Example" || person.Person.Gender != "female" || person.Raw.String("GrampsXML") == "" {
		t.Fatal(person, err)
	}
	if len(person.Identities) != 1 || person.Identities[0].ID != "TEST-123" {
		t.Fatal("identity attribute lost", person.Identities)
	}
	var element node
	if err := json.Unmarshal([]byte(person.Raw.String("GrampsXML")), &element); err != nil || element.child("futuretag").attr("value") != "kept" {
		t.Fatal("unknown native element lost", err)
	}
	names := linked(t, s, "person:_p1", "name")
	primary, _ := s.Get(names[0].To)
	alternate, _ := s.Get(names[1].To)
	if len(names) != 2 || !primary.Name.Primary || alternate.Name.Primary || alternate.Name.Surname != "Sample" || alternate.Name.SurnamePrefix != "van" || alternate.Name.Type != "Married Name" || len(linked(t, s, primary.Ref, "citation")) != 1 {
		t.Fatal("names not converted", primary, alternate)
	}
}

func assertXMLEventsAndReferences(t *testing.T, s *collection.Snapshot) {
	t.Helper()
	events := linked(t, s, "person:_p1", "event")
	if len(events) != 2 || events[0].EventRole() != "Primary" || events[1].EventRole() != "Witness" || !strings.Contains(events[1].Raw.String("GrampsXML"), "Age") {
		t.Fatal("event reference metadata lost", events)
	}
	birth, _ := s.Get("event:_e1")
	witnessed, _ := s.Get("event:_e3")
	marriage, _ := s.Get("event:_e2")
	if !events[0].PreferredVital() || events[1].PreferredVital() || birth.Date.Kind != "gramps" || birth.Date.Text != "about 1880-01-01" || birth.Event.Description != "Birth of Alice Example" {
		t.Fatal("birth not converted", birth, birth.Date)
	}
	if marriage.Date.Text != "estimated between 1878 and 1879" || witnessed.Date.Kind != "unrecognized" || !strings.Contains(witnessed.Date.Raw, `dualdated="1"`) {
		t.Fatal("dates not converted", marriage.Date, witnessed.Date)
	}
	media := linked(t, s, "person:_p1", "media")
	if len(media) != 1 || media[0].Media.Region == nil || media[0].Media.Region.Right != 60 || media[0].Private == nil || !*media[0].Private {
		t.Fatal("media reference region lost", media)
	}
	family := linked(t, s, "family:_f1", "child")
	parents, _ := s.Get("family:_f1")
	if len(family) != 1 || family[0].Child.Mother.Type != "Adopted" || family[0].Child.Father.Type != "Birth" || linked(t, s, "family:_f1", "event")[0].EventRole() != "Primary" || parents.Family == nil || parents.Family.Type != "Married" {
		t.Fatal("family references or relationship type lost", family, parents.Family)
	}
}

func assertXMLRepositoriesAndPlaces(t *testing.T, s *collection.Snapshot) {
	t.Helper()
	repository := linked(t, s, "source:_s1", "repository")
	if len(repository) != 1 || repository[0].Repository.CallNumber != "Book 8" || repository[0].Repository.MediaType != "Book" {
		t.Fatal("repository reference lost", repository)
	}
	town, _ := s.Get("place:_pl1")
	if parents := linked(t, s, "place:_pl1", "parent_place"); len(parents) != 1 || parents[0].To != "place:_pl2" || town.Place.Type != "Town" || town.Place.Latitude != "45.5" {
		t.Fatal("place hierarchy lost", parents)
	}
}

func assertXMLEvidenceFields(t *testing.T, s *collection.Snapshot) {
	t.Helper()
	note, _ := s.Get("note:_n1")
	archive, _ := s.Get("repository:_r1")
	scan, _ := s.Get("media:_m1")
	url, _ := s.Get(linked(t, s, "person:_p1", "url")[0].To)
	if note.Note.Text != "  Line one\nLine two & more" || note.Note.Type != "Transcript" || archive.Repository == nil || archive.Repository.Type != "Archive" || archive.Address == nil || *archive.Address.Street != "1 Example Road" || scan.Media.File != "scans/page.txt" || url.URL.Path != "https://example.org/alice" || url.URL.Type != "Web Home" {
		t.Fatal("record fields lost", note, archive, scan, url)
	}
	citation, _ := s.Get("citation:_c1")
	attributes := linked(t, s, "person:_p1", "attribute")
	occupation, _ := s.Get(attributes[0].To)
	addresses := linked(t, s, "person:_p1", "address")
	address, _ := s.Get(addresses[0].To)
	associations := linked(t, s, "person:_p1", "association")
	godmother, _ := s.Get(associations[0].To)
	witness, _ := s.Get(linked(t, s, "event:_e2", "attribute")[0].To)
	if citation.Citation.Confidence == nil || *citation.Citation.Confidence != 3 || len(attributes) != 1 || occupation.Attribute.Type != "Occupation" || occupation.Attribute.Value != "Weaver" || !occupation.Private || len(linked(t, s, occupation.Ref, "citation")) != 1 {
		t.Fatal("confidence or attribute lost", citation.Raw, attributes, occupation)
	}
	if len(addresses) != 1 || address.Address.Values()["street"] != "2 Example Lane" || address.Address.Values()["postal"] != "00001" || !address.Private || len(linked(t, s, address.Ref, "citation")) != 1 {
		t.Fatal("address lost", addresses, address)
	}
	if len(associations) != 1 || godmother.Association.Relationship != "Godmother" || linked(t, s, godmother.Ref, "associate")[0].To != "person:_p3" || witness.Attribute.Value != "Example witness" || len(linked(t, s, witness.Ref, "note")) != 1 {
		t.Fatal("association or event attribute lost", godmother, witness)
	}
}

func assertXMLDiagnostics(t *testing.T, s *collection.Snapshot) {
	t.Helper()
	if len(s.Media) != 1 || s.Media[0].Status != "not_checked" {
		t.Fatal(s.Media)
	}
	diagnostics := map[string]string{}
	for _, d := range s.Diagnostics {
		diagnostics[d.Code+" "+d.Ref] = d.Message
	}
	for key, want := range map[string]string{
		"unconverted person:_p1": "address/dateval, eventref/attribute, futuretag, name/call, tagref",
		"unconverted family:_f1": "attribute retained",
		"unconverted_section ":   "tags/tag (1)",
	} {
		if !strings.Contains(diagnostics[key], want) {
			t.Errorf("%s = %q, want %q", key, diagnostics[key], want)
		}
	}
	if _, reported := diagnostics["unconverted citation:_c1"]; reported || diagnostics["unconverted place:_pl1"] != "" || diagnostics["unconverted repository:_r1"] != "" || s.Complete {
		t.Fatal("diagnostics misreported", s.Diagnostics)
	}
}
