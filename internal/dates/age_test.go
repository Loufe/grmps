package dates

import "testing"

func TestCompletedAgeRange(t *testing.T) {
	for _, tc := range []struct {
		name, birth, event string
		minimum, maximum   int
		known              bool
	}{
		{"before birthday", "1870-10-10", "1939-08-15", 68, 68, true},
		{"on birthday", "1870-10-10", "1939-10-10", 69, 69, true},
		{"partial birth and event", "1870", "1939-08", 68, 69, true},
		{"bounded birth", "between 1868-10 and 1870-10", "1939-08-15", 68, 70, true},
		{"overlapping years", "1939", "1939-08", 0, 0, true},
		{"before birth", "1940", "1939", 0, 0, false},
		{"approximate birth", "about 1870", "1939", 0, 0, false},
		{"open-ended event", "1870", "after 1939", 0, 0, false},
		{"non-Gregorian birth", "1870-10-10 (Julian)", "1939", 0, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			birth, err := ParseDate(tc.birth)
			if err != nil {
				t.Fatal(err)
			}
			event, err := ParseDate(tc.event)
			if err != nil {
				t.Fatal(err)
			}
			minimum, maximum, known := CompletedAgeRange(birth, event)
			if minimum != tc.minimum || maximum != tc.maximum || known != tc.known {
				t.Fatalf("age range = %d–%d (%t), want %d–%d (%t)", minimum, maximum, known, tc.minimum, tc.maximum, tc.known)
			}
		})
	}
}
