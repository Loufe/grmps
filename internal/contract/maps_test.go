package contract_test

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestNativeMapDataBoundsAndTiles(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	file := filepath.Join(t.TempDir(), "synthetic-map.png")
	writeOCRFixture(t, file)
	media := s.written(t, "", "media", "upload", file)
	preview := s.command(t, "", "maps", "media", "edit", media.Str("gramps_id"), "--bounds", `[[-1,-2],[1,2]]`, "--dry-run")
	edit := s.command(t, "", "maps", "media", "edit", media.Str("gramps_id"), "--bounds", `[[-1,-2],[1,2]]`, "--expect", preview.Str("review_hash"))
	if edit["verified"] != true {
		t.Fatal("native bounds edit not verified", edit)
	}
	repeat := s.command(t, "", "maps", "media", "edit", media.Str("handle"), "--bounds", `[[-1.0,-2.00],[1,2]]`)
	if repeat.Str("outcome") != "unchanged" {
		t.Fatal("semantically identical bounds changed", repeat)
	}
	got := s.command(t, "", "maps", "media", "get", media.Str("gramps_id"))
	if got.Str("count") != "1" || resource.List(got["bounds_attributes"])[0]["valid_for_native_tiles"] != true {
		t.Fatal("native georeferencing inspection lost", got)
	}
	listed := s.command(t, "", "maps", "media", "list")
	if listed.Str("count") != "1" || listed["complete"] != true {
		t.Fatal("native map filter did not find layer", listed)
	}
	destination := filepath.Join(t.TempDir(), "tile.png")
	tile := s.command(t, "", "media", "tile", media.Str("gramps_id"), "--z", "0", "--x", "0", "--y", "0", "--output", destination)
	if tile.Str("mime") != "image/png" {
		t.Fatal("native tile MIME changed", tile)
	}
	stream, err := os.Open(destination)
	if err != nil {
		t.Fatal(err)
	}
	image, err := png.Decode(stream)
	testcheck.Check(t).Error(stream.Close())
	if err != nil || image.Bounds().Dx() != 256 || image.Bounds().Dy() != 256 {
		t.Fatal("native tile bytes invalid", err)
	}
	place := s.written(t, "", "places", "create", "--input", `{"name":{"value":"Synthetic coordinate"}}`)
	s.command(t, "", "maps", "places", "edit", place.Str("gramps_id"), "--latitude", "0", "--longitude", "0")
	point := s.command(t, "", "maps", "places", "get", place.Str("gramps_id"))
	if point["mapped"] != true || point.Str("latitude") != "0.0" && point.Str("latitude") != "0" {
		t.Fatal("native zero coordinate was lost", point)
	}
	geo := s.command(t, "", "maps", "places", "list", "--geojson")
	if geo.Str("type") != "FeatureCollection" || geo.Str("mapped_count") != "1" {
		t.Fatal("native GeoJSON conversion incomplete", geo)
	}
	s.command(t, "", "maps", "places", "edit", place.Str("handle"), "--clear")
	point = s.command(t, "", "maps", "places", "get", place.Str("handle"))
	if point["mapped"] != false {
		t.Fatal("cleared coordinates still mapped", point)
	}
	s.command(t, "", "maps", "media", "edit", media.Str("handle"), "--clear")
	listed = s.command(t, "", "maps", "media", "list")
	if listed.Str("count") != "0" {
		t.Fatal("cleared bounds still listed", listed)
	}
}
