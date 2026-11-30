package collection

import "github.com/Loufe/grmps/internal/gedcomdate"

// DecodeGEDCOMDate retains the original expression; unsupported expressions
// expose no interpreted components and remain available for explicit review.
func DecodeGEDCOMDate(raw string) Date {
	date := Date{Raw: raw, Kind: DateKindGEDCOM}
	parsed, err := gedcomdate.Parse(raw)
	if err != nil {
		return date
	}
	date.Modifier, date.Calendar, date.Text = parsed.Modifier, parsed.Calendar, parsed.Text
	date.First, date.Second = gedcomPart(parsed.First), gedcomPart(parsed.Second)
	return date
}

func gedcomPart(part *gedcomdate.Part) *DatePart {
	if part == nil {
		return nil
	}
	return &DatePart{Sign: part.Sign, Year: part.Year, Month: part.Month, Day: part.Day, DualYear: part.DualYear}
}
