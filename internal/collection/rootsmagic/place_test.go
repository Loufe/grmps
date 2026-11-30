package rootsmagic

import (
	"reflect"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
)

func TestPlaceCoordinatesConvertExactly(t *testing.T) {
	for _, test := range []struct {
		lat, long   any
		want        [2]string
		unconverted bool
	}{
		{int64(454215000), int64(-756972000), [2]string{"45.4215", "-75.6972"}, false},
		{int64(0), int64(0), [2]string{"", ""}, false},
		{nil, nil, [2]string{"", ""}, false},
		{int64(0), int64(5), [2]string{"0", "0.0000005"}, false},
		{int64(5), int64(0), [2]string{"0.0000005", "0"}, false},
		{int64(-1), int64(1799999999), [2]string{"-0.0000001", "179.9999999"}, false},
		{int64(900000000), int64(-1800000000), [2]string{"90", "-180"}, false},
		{int64(900000001), int64(0), [2]string{"", ""}, true},
		{int64(0), int64(1800000000), [2]string{"", ""}, true},
		{"45.4215", int64(0), [2]string{"", ""}, true},
	} {
		place := decodePlace(collection.Row{"Name": "Example town", "Latitude": test.lat, "Longitude": test.long})
		if place.Name != "Example town" || [2]string{place.Latitude, place.Longitude} != test.want || (len(place.Unconverted) != 0) != test.unconverted {
			t.Fatal(test, place)
		}
		if test.unconverted && !reflect.DeepEqual(place.Unconverted[0].Fields, []string{"Latitude", "Longitude"}) {
			t.Fatal("unconverted coordinates lost their source columns", place.Unconverted)
		}
	}
}

func TestAddressColumnsConvertAndListWhatGrampsCannotHold(t *testing.T) {
	row := collection.Row{"Name": "Home", "Street1": "1 Example road", "Street2": "Unit 2", "City": "Example city", "Zip": "A1A 1A1",
		"Phone1": "555-0100", "Phone2": "555-0101", "Email": "home@example.invalid", "Latitude": int64(0), "Longitude": int64(7), "Note": collection.Blob{Base64: "Tm90ZQ=="}}
	address := decodeAddress(row)
	want := map[string]string{"street": "1 Example road\nUnit 2", "city": "Example city", "state": "", "postal": "A1A 1A1", "country": "", "phone": "555-0100; 555-0101"}
	if !reflect.DeepEqual(address.Values(), want) {
		t.Fatal("address columns converted incorrectly", address.Values())
	}
	if len(address.Unconverted) != 1 || !reflect.DeepEqual(address.Unconverted[0].Fields, []string{"Name", "Email", "Longitude", "Note"}) {
		t.Fatal("unconvertible address columns were not listed", address.Unconverted)
	}
	// A repository converts its name, e-mail and note itself, but its address
	// still lists them for an owner that uses it as a mailing address.
	if repository := decodeRepository(row); !reflect.DeepEqual(repository.Unconverted(address), []collection.Unconverted{{Fields: []string{"Longitude"}, Reason: "Gramps addresses have no such fields"}}) {
		t.Fatal("repository listed columns it converts", repository.Unconverted(address))
	}
	// A non-integer coordinate is unconverted content too, as for places.
	if text := decodeAddress(collection.Row{"Latitude": "45.4215"}); len(text.Unconverted) != 1 || !reflect.DeepEqual(text.Unconverted[0].Fields, []string{"Latitude"}) {
		t.Fatal("non-integer address coordinate was not listed", text.Unconverted)
	}
	if empty := decodeAddress(collection.Row{"Latitude": int64(0), "Note": ""}); len(empty.Unconverted) != 0 {
		t.Fatal("empty columns were reported unconverted", empty.Unconverted)
	}
}
