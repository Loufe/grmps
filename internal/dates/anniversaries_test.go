package dates

import "testing"

func TestAnniversaryDatesAcceptsMasksAndInclusiveBoundaries(t *testing.T) {
	for _, dates := range []string{"*/2/29", "2024/2/29", "*/*/31", "1900/*/*", "1900/1/2-1900/1/3", "1900/1/1-2000/12/31", "-1900/1/3", "1900/1/2-"} {
		if err := AnniversaryDates(dates); err != nil {
			t.Fatal("valid date selector rejected", dates, err)
		}
	}
	for _, dates := range []string{"", "*/2/30", "1900/2/29", "1999/2/29", "*/0/1", "*/13/1", "1/1", "x/1/1", "2026-01-01", "1900/1/3-1900/1/2", "*/12/31-*/1/1"} {
		if err := AnniversaryDates(dates); err == nil {
			t.Fatal("invalid date selector accepted", dates)
		}
	}
}
