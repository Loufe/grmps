package resource

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
)

// MediaFileView names native binary representations. Crop coordinates are
// integer percentages in the orientation displayed by Gramps Web.
type MediaFileView struct {
	Variant string
	Size    int
	Region  []int
	Square  bool
	Z, X, Y int
	MaxZoom *int
}

func ParseMediaRegion(value string) ([]int, error) {
	parts := strings.Split(value, ",")
	if len(parts) != 4 {
		return nil, fault.InvalidInput(errors.New("region must be X1,Y1,X2,Y2 in integer percentages"))
	}
	region := make([]int, 4)
	for i, part := range parts {
		var err error
		region[i], err = strconv.Atoi(strings.TrimSpace(part))
		if err != nil {
			return nil, fault.InvalidInput(errors.New("region coordinates must be integer percentages"))
		}
	}
	if err := ValidateMediaRegion(region); err != nil {
		return nil, fault.InvalidInput(err)
	}
	return region, nil
}

// ValidateMediaRegion checks a native media region: four coordinates.
func ValidateMediaRegion(region []int) error {
	if len(region) != 4 {
		return errors.New("region needs four coordinates")
	}
	for _, value := range region {
		if value < 0 || value > 100 {
			return errors.New("region percentages must be between 0 and 100")
		}
	}
	if region[0] >= region[2] || region[1] >= region[3] {
		return errors.New("region must have positive width and height")
	}
	return nil
}

func (view MediaFileView) Path(handle string) (string, url.Values, error) {
	base := "media/" + url.PathEscape(handle)
	query := url.Values{}
	if view.Variant == "tile" {
		if view.Size != 0 || view.Region != nil || view.Square {
			return "", nil, errors.New("tiles cannot resize, crop or square the native output")
		}
		// The server checks the zoom and grid.
		if view.MaxZoom != nil {
			query.Set("max_zoom", strconv.Itoa(*view.MaxZoom))
		}
		return fmt.Sprintf("%s/tile/%d/%d/%d", base, view.Z, view.X, view.Y), query, nil
	}
	if view.Variant == "original" {
		if view.Size != 0 || view.Region != nil || view.Square {
			return "", nil, errors.New("original download cannot resize or crop")
		}
		query.Set("download", "true")
		return base + "/file", query, nil
	}
	if view.Variant != "preview" && view.Variant != "thumbnail" && view.Variant != "crop" {
		return "", nil, errors.New("unknown media representation")
	}
	if view.Size < 0 || view.Variant != "crop" && view.Size == 0 {
		return "", nil, errors.New("image size must be positive; crop size 0 retains the cropped original dimensions")
	}
	if view.Region != nil {
		if err := ValidateMediaRegion(view.Region); err != nil {
			return "", nil, err
		}
		base += fmt.Sprintf("/cropped/%d/%d/%d/%d", view.Region[0], view.Region[1], view.Region[2], view.Region[3])
	} else if view.Variant == "crop" {
		return "", nil, errors.New("crop requires --region")
	}
	if view.Size > 0 {
		base += fmt.Sprintf("/thumbnail/%d", view.Size)
	}
	query.Set("square", strconv.FormatBool(view.Square))
	return base, query, nil
}
