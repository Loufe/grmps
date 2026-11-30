package rootsmagic

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/Loufe/grmps/internal/collection"
)

// decodePlace reads a PlaceTable row. RootsMagic has no Gramps place type, so
// places keep the Gramps default.
func decodePlace(row collection.Row) *collection.Place {
	place := &collection.Place{Name: row.String("Name")}
	lat, long, err := coordinates(row)
	if err != nil {
		place.Unconverted = []collection.Unconverted{{Fields: []string{"Latitude", "Longitude"}, Reason: err.Error()}}
	} else {
		place.Latitude, place.Longitude = lat, long
	}
	return place
}

// decodeAddress maps AddressTable columns to Gramps address fields, for
// mailing addresses and repositories alike. RootsMagic has no locality. The
// columns a Gramps address cannot hold are listed as unconverted; a
// repository names those it converts itself.
func decodeAddress(row collection.Row) *collection.Address {
	text := func(value string) *string { return &value }
	address := &collection.Address{
		Street: text(joinColumns(row, "\n", "Street1", "Street2")), City: text(row.String("City")), State: text(row.String("State")),
		Postal: text(row.String("Zip")), Country: text(row.String("Country")), Phone: text(joinColumns(row, "; ", "Phone1", "Phone2")),
	}
	lost := []string{}
	for _, key := range []string{"Name", "Fax", "Email", "URL"} {
		if row.String(key) != "" {
			lost = append(lost, key)
		}
	}
	for _, key := range []string{"Latitude", "Longitude"} {
		if addressCoordinate(row, key) != "" {
			lost = append(lost, key)
		}
	}
	if row.Text("Note") != "" {
		lost = append(lost, "Note")
	}
	if len(lost) > 0 {
		address.Unconverted = []collection.Unconverted{{Fields: lost, Reason: "Gramps addresses have no such fields"}}
	}
	return address
}

// addressCoordinate renders an AddressTable coordinate column, empty when it
// is unset: null, or the zero RootsMagic stores for no coordinate. Any other
// value, integer or not, is native content an address cannot hold.
func addressCoordinate(row collection.Row, key string) string {
	switch value := row[key].(type) {
	case nil:
		return ""
	case int64:
		if value == 0 {
			return ""
		}
		return strconv.FormatInt(value, 10)
	case collection.Blob:
		return row.Text(key)
	default:
		return fmt.Sprint(value)
	}
}

// joinColumns joins a row's non-empty text columns.
func joinColumns(row collection.Row, separator string, keys ...string) string {
	values := []string{}
	for _, key := range keys {
		if value := row.String(key); value != "" {
			values = append(values, value)
		}
	}
	return strings.Join(values, separator)
}

// coordinates converts PlaceTable degrees × 10^7. RootsMagic stores 0 in both
// columns for a place without coordinates, so 0,0 is unset; a single 0 is the
// equator or the prime meridian.
func coordinates(row collection.Row) (string, string, error) {
	var degrees [2]int64
	for i, key := range []string{"Latitude", "Longitude"} {
		switch value := row[key].(type) {
		case nil:
		case int64:
			degrees[i] = value
		default:
			return "", "", errors.New("native " + key + " is not an integer")
		}
	}
	if degrees == [2]int64{} {
		return "", "", nil
	}
	latitude, err := collection.DecimalCoordinate(scaledDegrees(degrees[0]), true)
	if err != nil {
		return "", "", err
	}
	longitude, err := collection.DecimalCoordinate(scaledDegrees(degrees[1]), false)
	if err != nil {
		return "", "", err
	}
	return latitude, longitude, nil
}

// scaledDegrees formats integer degrees × 10^7 as exact decimal degrees.
func scaledDegrees(value int64) string {
	digits, sign := strconv.FormatInt(value, 10), ""
	if value < 0 {
		digits, sign = digits[1:], "-"
	}
	if len(digits) < 8 {
		digits = strings.Repeat("0", 8-len(digits)) + digits
	}
	whole, fraction := digits[:len(digits)-7], strings.TrimRight(digits[len(digits)-7:], "0")
	if fraction == "" {
		return sign + whole
	}
	return sign + whole + "." + fraction
}
