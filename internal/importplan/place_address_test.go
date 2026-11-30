package importplan

import (
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/rootsmagicfake"
)

// RootsMagic degrees × 10^7 convert exactly; 0,0 is unset, a single zero is
// the equator or prime meridian, and out-of-range values need review.
func TestRootsMagicPlaceCoordinatesConvertFromTypedPlace(t *testing.T) {
	for _, test := range []struct {
		lat, long   int64
		want        []string
		unconverted string
	}{
		{454215000, -756972005, []string{"45.4215", "-75.6972005"}, ""},
		{0, 0, nil, ""},
		{0, 5, []string{"0", "0.0000005"}, ""},
		{900000001, 0, nil, "place Latitude, Longitude retained in bundle; latitude must be"},
	} {
		file := rootsmagicfake.New(t, `ALTER TABLE PlaceTable ADD COLUMN Latitude INTEGER; ALTER TABLE PlaceTable ADD COLUMN Longitude INTEGER;
UPDATE PlaceTable SET Latitude=`+strconv.FormatInt(test.lat, 10)+`, Longitude=`+strconv.FormatInt(test.long, 10)+` WHERE PlaceID=8;`)
		s := savedRootsMagicPerson(t, file)
		place, err := s.Get("place:8")
		if err != nil {
			t.Fatal(err)
		}
		p := planner{s: s, aliases: map[string]string{}}
		input := p.place(*place)
		_, typed := input["place_type"]
		if input.Str("title") != "Example town" || input.Obj("name").Str("value") != "Example town" || typed {
			t.Fatal("place name or type changed", input)
		}
		if lat, present := input["lat"]; test.want == nil && present || test.want != nil && (lat != test.want[0] || input["long"] != test.want[1]) {
			t.Fatal(test, input)
		}
		if test.unconverted == "" && len(p.issues) != 0 || test.unconverted != "" && (len(p.issues) != 1 || p.issues[0].Key() != "unconverted:place:8" || !strings.HasPrefix(p.issues[0].Message, test.unconverted)) {
			t.Fatal(test, p.issues)
		}
	}
}

// Address columns convert with the fields RootsMagic can express; only those
// fields decide whether an existing Gramps address is the same one, and the
// columns Gramps cannot hold are reported for review.
func TestRootsMagicAddressesConvertFromTypedAddress(t *testing.T) {
	file := rootsmagicfake.New(t, rootsmagicfake.RepositoryFixture, `
INSERT INTO AddressTable VALUES(70,0,'','1 Example road','Unit 2','Example city','Example state','A1A 1A1','Example country','555-0100','555-0101','','home@example.invalid','',0,0,'Address note');
INSERT INTO AddressLinkTable VALUES(71,0,70,1,0,'');
INSERT INTO AddressTable VALUES(72,0,'','2 Example lane','','Example city','','','','','','','','',0,0,'');
INSERT INTO AddressLinkTable VALUES(73,0,72,1,0,'');`)
	s := savedRootsMagicPerson(t, file)
	p := planner{s: s, aliases: map[string]string{}}
	existing := map[string]any{"street": "2 Example lane", "locality": "Example quarter", "city": "Example city", "state": "", "postal": "", "country": "", "phone": ""}
	base := resource.Object{"address_list": []any{existing}}
	if !p.appendOwned(base, "person:1", "address", "address_list") {
		t.Fatal("person addresses not found")
	}
	addresses := resource.List(base["address_list"])
	want := resource.Object{"street": "1 Example road\nUnit 2", "city": "Example city", "state": "Example state", "postal": "A1A 1A1", "country": "Example country", "phone": "555-0100; 555-0101", "private": false}
	if len(addresses) != 2 || !reflect.DeepEqual(addresses[1], want) {
		t.Fatal("address converted differently or an equal existing address was duplicated", addresses)
	}
	if len(p.issues) != 1 || p.issues[0].Key() != "unconverted:address:70" || p.issues[0].Message != "address Email, Note of person:1 retained in bundle; Gramps addresses have no such fields" {
		t.Fatal("unconvertible address columns not reported", p.issues)
	}
}

// A repository converts its address, name, web address, e-mail and note;
// only the address columns neither a Gramps repository nor its address can
// hold are reported.
func TestRootsMagicRepositoryReportsOnlyUnconvertedAddressColumns(t *testing.T) {
	s := savedRootsMagicPerson(t, rootsmagicfake.New(t, rootsmagicfake.RepositoryFixture))
	repository, err := s.Get("repository:50")
	if err != nil {
		t.Fatal(err)
	}
	p := planner{s: s, aliases: map[string]string{}}
	input := p.repository(*repository)
	urls := []any{resource.Object{"path": "https://example.invalid/archive", "type": "Web Home", "private": false}, resource.Object{"path": "mailto:archive@example.invalid", "type": "E-mail", "private": false}}
	if input.Str("name") != "Example archive" || !reflect.DeepEqual(input["urls"], urls) || resource.List(input["address_list"])[0].Str("phone") != "111; 222" {
		t.Fatal("repository fields converted differently", input)
	}
	if len(p.issues) != 1 || p.issues[0].Key() != "unconverted:repository:50" || p.issues[0].Message != "address Fax retained in bundle; Gramps addresses have no such fields" {
		t.Fatal("repository address omissions reported inaccurately", p.issues)
	}
	// Re-imports find an earlier evidence note by its exact text.
	details := "RootsMagic repository details:\nStreet1: First street\nStreet2: Second line\nCity: Example city\nState: Example state\nZip: 12345\nCountry: Example country\nPhone1: 111\nPhone2: 222\nFax: 333\nEmail: archive@example.invalid\nURL: https://example.invalid/archive"
	if text := literalRecordEvidence(*repository, nil); !slices.Equal(text, []string{"Note:\nRepository note", details}) {
		t.Fatal("repository evidence lost its native details or exact text", text)
	}
}

// A person using a repository's address as a mailing address keeps only the
// address, so every column the address cannot hold is reported, including
// those the repository record converts itself.
func TestRootsMagicPersonUsingARepositoryAddressReportsEveryUnconvertedColumn(t *testing.T) {
	s := savedRootsMagicPerson(t, rootsmagicfake.New(t, rootsmagicfake.RepositoryFixture, `INSERT INTO AddressLinkTable VALUES(74,0,50,1,0,'');`))
	p := planner{s: s, aliases: map[string]string{}}
	base := resource.Object{}
	if !p.appendOwned(base, "person:1", "address", "address_list") {
		t.Fatal("person address not found")
	}
	if addresses := resource.List(base["address_list"]); len(addresses) != 1 || addresses[0].Str("street") != "First street\nSecond line" || addresses[0].Str("phone") != "111; 222" {
		t.Fatal("repository address converted differently", addresses)
	}
	if len(p.issues) != 1 || p.issues[0].Key() != "unconverted:repository:50" || p.issues[0].Message != "address Name, Fax, Email, URL, Note of person:1 retained in bundle; Gramps addresses have no such fields" {
		t.Fatal("person address omissions reported inaccurately", p.issues)
	}
}

// GEDCOM coordinates and address lines convert from the typed fields; GEDCOM
// has no place type and no address phone.
func TestGEDCOMPlacesAndAddressesConvertFromTypedFields(t *testing.T) {
	operations := prepareGEDCOM(t, "0 HEAD\n1 GEDC\n2 VERS 7.0\n0 @I1@ INDI\n1 NAME Alex /Example/\n1 BIRT\n2 PLAC Town\n3 MAP\n4 LATI N51.25\n4 LONG W1.5\n1 ADDR\n2 ADR1 1 Example Street\n2 ADR2 Flat 2\n2 CITY Sampletown\n2 CTRY Exampleland\n0 TRLR\n", "person:@I1@")
	var place, person planmodel.Operation
	for _, op := range operations {
		switch op.Key {
		case OperationKey("person:@I1@"):
			person = op
		default:
			if op.Type == "place" {
				place = op
			}
		}
	}
	if _, typed := place.Input["place_type"]; typed || place.Input.Str("title") != "Town" || place.Input.Obj("name").Str("value") != "Town" || place.Input.Str("lat") != "51.25" || place.Input.Str("long") != "-1.5" {
		t.Fatal("GEDCOM place converted differently", place.Input)
	}
	addresses := resource.List(person.Input["address_list"])
	keys := []string{}
	for key := range addresses[0] {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	if len(addresses) != 1 || addresses[0].Str("street") != "1 Example Street" || addresses[0].Str("locality") != "Flat 2" || addresses[0].Str("country") != "Exampleland" || !slices.Equal(keys, []string{"city", "country", "locality", "postal", "private", "state", "street"}) {
		t.Fatal("GEDCOM address converted differently", addresses)
	}
}

// GEDCOM and Gramps XML keep places, names, addresses and media file details
// only in typed fields beside their native source, so source comparisons must
// compare those.
func TestSourceComparisonReportsTypedFieldCorrections(t *testing.T) {
	type export struct{ lat, nickname, city, checksum, mime string }
	xml := func(e export) collection.Bundle {
		return readXMLBundle(t, `<database xmlns="http://gramps-project.org/xml/1.7.2/"><events><event handle="e"><type>Birth</type><place hlink="pl"/></event></events>`+
			`<people><person handle="alice"><name type="Birth Name"><first>Alice</first><surname>Example</surname><nick>`+e.nickname+`</nick></name><eventref hlink="e" role="Primary"/><objref hlink="m"/><address><city>`+e.city+`</city></address></person></people>`+
			`<places><placeobj handle="pl" type="Town"><pname value="Example town"/><coord lat="`+e.lat+`" long="-73.5"/></placeobj></places>`+
			`<objects><object handle="m"><file src="scan.jpg" mime="`+e.mime+`" checksum="`+e.checksum+`" description="Example scan"/></object></objects></database>`, "person:alice")
	}
	original := export{"45.5", "Al", "Example town", "0123456789abcdef0123456789abcdef", "image/jpeg"}
	with := func(change func(*export)) collection.Bundle {
		e := original
		change(&e)
		return xml(e)
	}
	before := xml(original)
	for _, tc := range []struct {
		name    string
		current collection.Bundle
		source  string
	}{
		{"place", with(func(e *export) { e.lat = "45.6" }), "place:pl"},
		{"name", with(func(e *export) { e.nickname = "Ally" }), "name:alice:1"},
		{"address", with(func(e *export) { e.city = "Other town" }), "address:person:alice:1"},
		{"media checksum", with(func(e *export) { e.checksum = "fedcba9876543210fedcba9876543210" }), "media:m"},
		{"media MIME", with(func(e *export) { e.mime = "image/png" }), "media:m"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			report := compareAppliedImport(t, grampsfake.New(t), before, tc.current)
			changed := map[string]bool{}
			for _, change := range report.Changes {
				changed[change.Source] = changed[change.Source] || len(change.SourceChanges) > 0
			}
			if !changed[tc.source] {
				t.Fatal("typed source correction was hidden", report.Changes)
			}
		})
	}
	if report := compareAppliedImport(t, grampsfake.New(t), before, xml(original)); slices.ContainsFunc(report.Changes, func(change SourceChange) bool { return len(change.SourceChanges) > 0 }) {
		t.Fatal("unchanged typed content reported as changed", report.Changes)
	}
}
