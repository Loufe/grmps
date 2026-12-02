package resource

import (
	"context"
	"errors"
	"math"
	"net/url"
	"strconv"
	"strings"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/output"
)

// MapMedia shows where one image sits on the map, or lists the images with map:bounds attributes.
func MapMedia(ctx context.Context, client *gramps.Client, ref string, limit int) (output.Text, error) {
	if ref != "" {
		record, err := NewLookup(client).Find(ctx, Media, ref)
		if err != nil {
			return nil, err
		}
		details, err := mapBoundsDetails(record)
		if err != nil {
			return nil, err
		}
		return details, nil
	}
	// Same native attribute filter used by the map UI; compact fields retain
	// the full bounds attributes and evidence rather than scanning all media.
	rules, _ := EncodeText(Object{"rules": []any{map[string]any{"name": "HasAttribute", "values": []any{MapBoundsType, "*"}, "regex": true}}})
	query := url.Values{"rules": {rules}, "keys": {"handle,gramps_id,desc,attribute_list,mime,checksum"}}
	collection, err := ReadPages(ctx, client, "media/", query, Paging{Page: 1, Size: 100, Limit: limit, All: true})
	if err != nil {
		return nil, err
	}
	records := []MediaMap{}
	for _, record := range collection.Records {
		details, err := mapBoundsDetails(record)
		if err != nil {
			return nil, err
		}
		records = append(records, details)
	}
	return MediaMaps{ListingOf(records, collection.Total, collection.Complete)}, nil
}

// MapPlace names a place and its native coordinate strings.
type MapPlace struct {
	Handle            string         `json:"handle"`
	GrampsID          string         `json:"gramps_id"`
	Name              string         `json:"name"`
	NativeCoordinates MapCoordinates `json:"native_coordinates"`
}

// MapCoordinates are a place's native latitude and longitude strings.
type MapCoordinates struct {
	Lat  string `json:"lat"`
	Long string `json:"long"`
}

// PlaceMap is one place's map point: the converted coordinates and their GeoJSON feature when mapped, or the reason there is no point.
type PlaceMap struct {
	MapPlace
	Mapped    bool        `json:"mapped"`
	Reason    string      `json:"reason,omitempty"`
	Latitude  any         `json:"latitude,omitzero"`
	Longitude any         `json:"longitude,omitzero"`
	Feature   *MapFeature `json:"feature,omitempty"`
}

// MapFeature is a GeoJSON point feature for a mapped place.
type MapFeature struct {
	Type       string      `json:"type"`
	Geometry   MapGeometry `json:"geometry"`
	Properties MapPlace    `json:"properties"`
}

// MapGeometry is a GeoJSON point, longitude first.
type MapGeometry struct {
	Type        string `json:"type"`
	Coordinates []any  `json:"coordinates"`
}

func placeMapDetails(place Object) (PlaceMap, error) {
	profile := place.Obj("profile")
	if profile == nil {
		return PlaceMap{}, errors.New("native place response omitted its coordinate profile")
	}
	result := PlaceMap{MapPlace: MapPlace{Handle: place.Str("handle"), GrampsID: place.Str("gramps_id"), Name: profile.Str("name"), NativeCoordinates: MapCoordinates{Lat: place.Str("lat"), Long: place.Str("long")}}}
	// Gramps converts empty coordinates to zero. An absent coordinate must
	// not become an invented point at the equator or prime meridian.
	if strings.TrimSpace(place.Str("lat")) == "" || strings.TrimSpace(place.Str("long")) == "" {
		result.Reason = "Both native coordinate strings are required for a map point."
		return result, nil
	}
	lat, latErr := strconv.ParseFloat(profile.Str("lat"), 64)
	lon, lonErr := strconv.ParseFloat(profile.Str("long"), 64)
	if latErr != nil || lonErr != nil || math.IsNaN(lat) || math.IsNaN(lon) || math.IsInf(lat, 0) || math.IsInf(lon, 0) || lat < -90 || lat > 90 || lon < -180 || lon > 180 {
		result.Reason = "Native coordinate conversion returned no valid WGS84 point."
		return result, nil
	}
	result.Mapped, result.Latitude, result.Longitude = true, profile["lat"], profile["long"]
	result.Feature = &MapFeature{Type: "Feature", Geometry: MapGeometry{Type: "Point", Coordinates: []any{profile["long"], profile["lat"]}}, Properties: result.MapPlace}
	return result, nil
}

// PlacesMap lists places with their map points: every place under records, or under GeoJSON a FeatureCollection of the mapped places' features beside the unmapped places.
type PlacesMap struct {
	Type          string       `json:"type,omitempty"`
	Features      []MapFeature `json:"features,omitzero"`
	Unmapped      []PlaceMap   `json:"unmapped,omitzero"`
	Records       []PlaceMap   `json:"records,omitzero"`
	Count         int          `json:"count"`
	Total         *int         `json:"total"`
	Complete      bool         `json:"complete"`
	MappedCount   int          `json:"mapped_count"`
	UnmappedCount int          `json:"unmapped_count"`
}

// MapPlaces shows one place's map point, or lists places with theirs.
func MapPlaces(ctx context.Context, client *gramps.Client, ref string, limit int, geoJSON bool) (output.Text, error) {
	if ref != "" {
		body, err := Get(ctx, client, Places, ref, url.Values{"profile": {"all"}})
		if err != nil {
			return nil, err
		}
		var place Object
		if jsoninput.Decode(body, &place) != nil {
			return nil, errors.New("invalid native place response")
		}
		details, err := placeMapDetails(place)
		if err != nil {
			return nil, err
		}
		return details, nil
	}
	query := url.Values{"profile": {"all"}, "keys": {"handle,gramps_id,name,lat,long,profile"}}
	collection, err := ReadPages(ctx, client, "places/", query, Paging{Page: 1, Size: 100, Limit: limit, All: true})
	if err != nil {
		return nil, err
	}
	records, features, unmapped := []PlaceMap{}, []MapFeature{}, []PlaceMap{}
	for _, place := range collection.Records {
		details, err := placeMapDetails(place)
		if err != nil {
			return nil, err
		}
		records = append(records, details)
		if details.Feature != nil {
			features = append(features, *details.Feature)
		} else {
			unmapped = append(unmapped, details)
		}
	}
	result := PlacesMap{Count: len(records), Total: collection.Total, Complete: collection.Complete, MappedCount: len(features), UnmappedCount: len(unmapped)}
	if geoJSON {
		result.Type, result.Features, result.Unmapped = "FeatureCollection", features, unmapped
	} else {
		result.Records = records
	}
	return result, nil
}
