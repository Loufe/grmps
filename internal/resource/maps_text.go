package resource

import (
	"fmt"
	"io"

	"github.com/Loufe/grmps/internal/output"
)

func (r PlaceMap) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line(r.GrampsID, r.Name)
	p.Fields(output.Field("Latitude", r.Latitude), output.Field("Longitude", r.Longitude), output.Field("Mapping", r.Reason))
	return p.Err()
}

func (r PlacesMap) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Fields(output.Field("Mapped", r.MappedCount), output.Field("Unmapped", r.UnmappedCount))
	places := r.Records
	if places == nil {
		places = make([]PlaceMap, 0, r.Count)
		for _, point := range r.Features {
			places = append(places, PlaceMap{MapPlace: point.Properties, Latitude: point.Geometry.Coordinates[1], Longitude: point.Geometry.Coordinates[0]})
		}
		places = append(places, r.Unmapped...)
	}
	ListingOf(places, r.Total, r.Complete).RenderText(p, "Places", "increase or remove --limit",
		[]string{"ID", "Place", "Latitude", "Longitude", "Status"}, func(place PlaceMap) []string {
			return []string{place.GrampsID, place.Name, coordinate(place.Latitude), coordinate(place.Longitude), place.Reason}
		})
	return p.Err()
}

func coordinate(value any) string {
	if value == nil {
		return ""
	}
	return fmt.Sprint(value)
}

func (r MediaMap) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line(r.GrampsID, r.Description)
	p.Fields(output.Field("Georeferenced", r.Georeferenced))
	p.Section("Map bounds", r.Count, func(p *output.Layout) {
		for _, attr := range r.BoundsAttributes {
			if attr.Valid {
				p.Linef("%d. %v", attr.AttributeIndex, attr.Bounds)
			} else {
				p.Linef("%d. %s", attr.AttributeIndex, attr.BoundsError)
			}
		}
	})
	return p.Err()
}

type MediaMaps struct{ Listing[MediaMap] }

func (r MediaMaps) WriteText(w io.Writer) error {
	p := output.NewText(w)
	r.RenderText(p, "Media", "increase or remove --limit", []string{"ID", "Description", "Map bounds"}, func(media MediaMap) []string {
		return []string{media.GrampsID, media.Description, fmt.Sprint(media.Count)}
	})
	return p.Err()
}
