package collection

import "testing"

func TestDecimalCoordinateRejectsNonNativeLongitudes(t *testing.T) {
	for _, value := range []string{"NaN", "Infinity", "0x1p1", "1e2", "181", "180"} {
		if _, err := DecimalCoordinate(value, false); err == nil {
			t.Fatal("invalid native longitude accepted", value)
		}
	}
}
