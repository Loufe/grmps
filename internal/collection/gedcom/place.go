package gedcom

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/identity"
)

// GEDCOM lists jurisdictions from the most specific to the broadest. Key each
// name by its enclosing place, so equal town names in different counties stay
// distinct without copying the entire suffix into every record.
func (d *decoder) place(n *node) string {
	if d.places == nil {
		d.places = map[string]string{}
		d.placeCoordinateConflicts = map[string]bool{}
	}
	parts := strings.Split(n.text(), ",")
	parent, gaps := "", 0
	for i := len(parts) - 1; i >= 0 && d.b.Err() == nil; i-- {
		name := strings.TrimSpace(parts[i])
		if name == "" {
			gaps++
			continue
		}
		key := parent + "\x00" + strconv.Itoa(gaps) + "\x00" + identity.IdentityText(name)
		ref := d.places[key]
		if ref == "" {
			// A place is named inside events, each with its own occurrence.
			// Those events keep the lines, so a bundle copies only the
			// occurrences of the events it selects.
			ref = d.add(collection.Record{Kind: "place", Label: name, Place: &collection.Place{Name: name}}, "", nil)
			d.places[key] = ref
			if parent != "" {
				d.b.Link(collection.Link{From: ref, To: parent, Kind: "parent_place"})
			}
		}
		parent = ref
		gaps = 0
	}
	if parent == "" {
		d.b.Warn("place_jurisdiction", "", parent, fmt.Sprintf("GEDCOM PLAC on line %d has no usable jurisdiction", n.Line))
		return parent
	}
	for _, part := range parts {
		if strings.TrimSpace(part) == "" {
			d.b.Warn("place_jurisdiction", "", parent, fmt.Sprintf("GEDCOM PLAC on line %d has an empty jurisdiction; known enclosing places retained without assigning the missing level", n.Line))
			break
		}
	}
	n.used, n.owner = true, parent
	d.placeCoordinates(n.child("MAP"), parent)
	return parent
}

func (d *decoder) placeCoordinates(n *node, ref string) {
	if n == nil {
		return
	}
	lat, latOK := parseCoordinate(n.value("LATI"), true)
	lon, lonOK := parseCoordinate(n.value("LONG"), false)
	if !latOK || !lonOK {
		d.b.Warn("place_coordinates", "", ref, fmt.Sprintf("GEDCOM MAP on line %d needs valid latitude and longitude; coordinates retained for review", n.Line))
		return
	}
	n.used = true
	if d.placeCoordinateConflicts[ref] {
		return
	}
	d.b.Update(ref, func(r *collection.Record) {
		place := r.Place
		if place.Latitude != "" && (coordinateKey(place.Latitude) != coordinateKey(lat) || coordinateKey(place.Longitude) != coordinateKey(lon)) {
			place.Latitude, place.Longitude = "", ""
			d.placeCoordinateConflicts[ref] = true
			d.b.Warn("place_coordinates_conflict", "", ref, fmt.Sprintf("GEDCOM PLAC on line %d disagrees with coordinates for the same place; all coordinates retained for review", n.Line))
			return
		}
		if place.Latitude == "" {
			place.Latitude, place.Longitude = lat, lon
		}
	})
}

func parseCoordinate(text string, latitude bool) (string, bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", false
	}
	negative := false
	if strings.ContainsAny(text[:1], "NSEWnsew") {
		direction := strings.ToUpper(text[:1])
		if latitude && direction != "N" && direction != "S" || !latitude && direction != "E" && direction != "W" {
			return "", false
		}
		if direction == "S" || direction == "W" {
			negative = true
		}
		text = strings.TrimSpace(text[1:])
		if strings.HasPrefix(text, "+") || strings.HasPrefix(text, "-") {
			return "", false
		}
	}
	if negative {
		text = "-" + text
	}
	value, err := collection.DecimalCoordinate(text, latitude)
	// Native WGS84 represents the 180th meridian as -180, never +180.
	if err != nil && !latitude && coordinateKey(text) == "180" {
		value, err = collection.DecimalCoordinate("-"+strings.TrimPrefix(text, "+"), false)
	}
	if err != nil {
		return "", false
	}
	value = strings.TrimPrefix(value, "+")
	if coordinateKey(value) == "0" {
		value = strings.TrimPrefix(value, "-")
	}
	return value, true
}

// Compare decimal strings exactly while keeping the first supplied precision
// in native fields. A float round trip would discard significant digits.
func coordinateKey(text string) string {
	negative := strings.HasPrefix(text, "-")
	text = strings.TrimPrefix(strings.TrimPrefix(text, "-"), "+")
	whole, fraction, _ := strings.Cut(text, ".")
	whole, fraction = strings.TrimLeft(whole, "0"), strings.TrimRight(fraction, "0")
	if whole == "" {
		whole = "0"
	}
	if fraction != "" {
		whole += "." + fraction
	}
	if negative && whole != "0" {
		whole = "-" + whole
	}
	return whole
}
