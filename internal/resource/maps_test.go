package resource

import (
	"encoding/json"
	"testing"
)

func TestPlaceMapDoesNotInventCoordinatesFromEmptyNativeFields(t *testing.T) {
	place := Object{"lat": "", "long": "", "profile": map[string]any{"lat": json.Number("0"), "long": json.Number("0")}}
	details, err := placeMapDetails(place)
	if err != nil || details.Mapped {
		t.Fatalf("empty coordinates became a point: %v %v", details, err)
	}
	place["lat"], place["long"] = "0", "0"
	details, err = placeMapDetails(place)
	if err != nil || !details.Mapped {
		t.Fatalf("explicit zero point missing: %v %v", details, err)
	}
	place["lat"] = ""
	details, err = placeMapDetails(place)
	if err != nil || details.Mapped {
		t.Fatalf("incomplete coordinate pair became a point: %v %v", details, err)
	}
}

func TestMapBoundsNativeValidationAndTileGrid(t *testing.T) {
	for _, value := range []string{`[[1,2],[3,4]]`, `[[-90,-180],[90,180]]`} {
		if _, err := MapBounds([]byte(value)); err != nil {
			t.Fatal("valid native bounds rejected", err)
		}
	}
	for _, value := range []string{`[[3,2],[1,4]]`, `[[1,170],[3,-170]]`, `[[1,2],[1,4]]`, `[[91,2],[92,3]]`, `[[1,"2"],[3,4]]`, `[[1,2],[3,4,5]]`, `[[1,2]]`} {
		if _, err := MapBounds([]byte(value)); err == nil {
			t.Fatal("invalid bounds accepted", value)
		}
	}
	path, _, err := (MediaFileView{Variant: "tile", Z: 2, X: 1, Y: 3}).Path("handle")
	if err != nil || path != "media/handle/tile/2/1/3" {
		t.Fatal("native tile path incorrect", path, err)
	}
}

func TestEditMapBoundsStoresCompactJSON(t *testing.T) {
	bounds, err := MapBounds([]byte(`[[1, 2], [3, 4]]`))
	if err != nil {
		t.Fatal(err)
	}
	for _, media := range []Object{{}, {"attribute_list": []any{map[string]any{"type": MapBoundsType, "value": "[[0,0],[1,1]]"}}}} {
		if err := EditMapBounds(media, bounds, -1, false); err != nil {
			t.Fatal(err)
		}
		attrs, _, _ := media.ObjectsField("attribute_list")
		if len(attrs) != 1 || attrs[0]["value"] != "[[1,2],[3,4]]" {
			t.Fatalf("stored bounds are not compact JSON: %q", attrs)
		}
	}
}
