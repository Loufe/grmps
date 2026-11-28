package collection

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
)

var decimalCoordinatePattern = regexp.MustCompile(`^[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)$`)

// DecimalCoordinate validates native WGS84 decimal degrees without losing
// precision. Collection adapters and live place edits share these rules.
func DecimalCoordinate(value string, latitude bool) (string, error) {
	if !decimalCoordinatePattern.MatchString(value) {
		return "", errors.New("coordinates require plain decimal degrees; use generic place fields to retain native DMS notation")
	}
	n, err := strconv.ParseFloat(value, 64)
	bound := 180.0
	axis := "longitude"
	if latitude {
		bound, axis = 90, "latitude"
	}
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || n < -bound || n > bound || !latitude && n == 180 {
		return "", fmt.Errorf("%s must be a finite decimal degree value in the native WGS84 range; longitude excludes +180", axis)
	}
	// Native place fields are strings; retain the caller's decimal precision.
	return value, nil
}
