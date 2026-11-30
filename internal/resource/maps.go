package resource

import (
	"encoding/json"
	"errors"
	"math"
	"math/big"
	"slices"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/jsoninput"
)

const MapBoundsType = "map:bounds"

func MapBounds(data []byte) ([]any, error) {
	var corners []any
	if jsoninput.DecodeStrict(data, &corners) != nil || len(corners) != 2 {
		return nil, errors.New("map bounds require [[south,west],[north,east]] as JSON numbers")
	}
	values := [4]float64{}
	for i, corner := range corners {
		coords, ok := corner.([]any)
		if !ok || len(coords) != 2 {
			return nil, errors.New("each map corner requires latitude and longitude")
		}
		for j, coord := range coords {
			number, ok := coord.(json.Number)
			if !ok {
				return nil, errors.New("map coordinates must be JSON numbers")
			}
			n, err := number.Float64()
			bound := 180.0
			if j == 0 {
				bound = 90
			}
			if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || n < -bound || n > bound {
				return nil, errors.New("map coordinates must be finite WGS84 latitude/longitude values")
			}
			values[2*i+j] = n
		}
	}
	if values[0] >= values[2] || values[1] >= values[3] {
		return nil, errors.New("native tiles require south < north and west < east; reversed corners and dateline-spanning bounds are unsupported")
	}
	return corners, nil
}

// MediaMap is where one image sits on the map: its map:bounds attributes in list order, of which native tiles use the first.
type MediaMap struct {
	Handle           string               `json:"handle"`
	GrampsID         string               `json:"gramps_id"`
	Description      string               `json:"description"`
	Georeferenced    bool                 `json:"georeferenced"`
	NativeAttribute  string               `json:"native_attribute"`
	CornerOrder      string               `json:"corner_order"`
	Count            int                  `json:"count"`
	BoundsAttributes []MapBoundsAttribute `json:"bounds_attributes"`
}

// MapBoundsAttribute is one map:bounds attribute with its position in the attribute list and either its validated corners or why they are invalid.
type MapBoundsAttribute struct {
	AttributeIndex int    `json:"attribute_index"`
	Attribute      Object `json:"attribute"`
	Effective      bool   `json:"effective_for_native_tiles"`
	Valid          bool   `json:"valid_for_native_tiles"`
	Bounds         []any  `json:"bounds,omitempty"`
	BoundsError    string `json:"bounds_error,omitempty"`
}

func mapBoundsDetails(media Object) (MediaMap, error) {
	attrs, _, err := media.ObjectsField("attribute_list")
	if err != nil {
		return MediaMap{}, err
	}
	selected := []MapBoundsAttribute{}
	for index, attr := range attrs {
		if AttributeType(attr) != MapBoundsType {
			continue
		}
		item := MapBoundsAttribute{AttributeIndex: index, Attribute: attr, Effective: len(selected) == 0}
		if bounds, err := MapBounds([]byte(attr.Str("value"))); err != nil {
			item.BoundsError = err.Error()
		} else {
			item.Valid, item.Bounds = true, bounds
		}
		selected = append(selected, item)
	}
	return MediaMap{Handle: media.Str("handle"), GrampsID: media.Str("gramps_id"), Description: media.Str("desc"), Georeferenced: len(selected) > 0, NativeAttribute: MapBoundsType, CornerOrder: "[[south latitude, west longitude], [north latitude, east longitude]]", Count: len(selected), BoundsAttributes: selected}, nil
}

func sameBounds(a, b []any) bool {
	for i := range 2 {
		left, right := a[i].([]any), b[i].([]any)
		for j := range 2 {
			x, ok := new(big.Rat).SetString(left[j].(json.Number).String())
			if !ok {
				return false
			}
			y, ok := new(big.Rat).SetString(right[j].(json.Number).String())
			if !ok || x.Cmp(y) != 0 {
				return false
			}
		}
	}
	return true
}

func EditMapBounds(media Object, bounds []any, index int, clear bool) error {
	if index < -1 {
		return errors.New("attribute index must be nonnegative when supplied")
	}
	attrs, _, err := media.ObjectsField("attribute_list")
	if err != nil {
		return err
	}
	items, _, err := media.ArrayField("attribute_list")
	if err != nil {
		return err
	}
	candidates := []int{}
	for i, attr := range attrs {
		if AttributeType(attr) == MapBoundsType {
			candidates = append(candidates, i)
		}
	}
	if index >= 0 && !slices.Contains(candidates, index) {
		return errors.New("selected attribute index is not a map:bounds attribute")
	}
	if index < 0 && len(candidates) > 1 {
		return fault.Ambiguous(errors.New("multiple map:bounds attributes require --attribute-index from maps media get"))
	}
	if index < 0 && len(candidates) == 1 {
		index = candidates[0]
	}
	if clear {
		if index >= 0 {
			media["attribute_list"] = slices.Delete(items, index, index+1)
		}
		return nil
	}
	value, err := EncodeText(bounds)
	if err != nil {
		return err
	}
	if _, err := MapBounds([]byte(value)); err != nil {
		return err
	}
	if index >= 0 {
		old, err := MapBounds([]byte(attrs[index].Str("value")))
		if err == nil && sameBounds(old, bounds) {
			return nil
		}
		attrs[index]["value"] = value
		return nil
	}
	return SetAttribute(media, NewAttribute(Media, MapBoundsType, value))
}
