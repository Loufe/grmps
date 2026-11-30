package collection

import "testing"

func TestDateDisplay(t *testing.T) {
	for _, test := range []struct {
		date Date
		want string
	}{
		{DecodeDate(""), ""},
		{DecodeDate("."), ""},
		{DecodeDate("Tabout midsummer"), "about midsummer"},
		{DecodeDate("D.+18800312..+00000000.."), "1880-03-12"},
		{DecodeDate("DA+18800000..+00000000.."), "after 1880"},
		{DecodeDate("D.+18800000.A+00000000.."), "about 1880"},
		{DecodeDate("DR+18800000..+18850600.."), "between 1880 and 1885-06"},
		{DecodeDate("DS+18800000..+18850000.."), "from 1880 to 1885"},
		{DecodeDate("D.-00500000..+00000000.."), "D.-00500000..+00000000.."},
		{DecodeDate("D.+18800000/.+00000000.."), "D.+18800000/.+00000000.."},
		{DecodeDate("unrecognized native value"), "unrecognized native value"},
		// Lossy conversions keep the stored text.
		{DecodeDate("DA+18800000.A+00000000.."), "DA+18800000.A+00000000.."},
		{DecodeGEDCOMDate("INT 1880 (about then)"), "INT 1880 (about then)"},
		// Invalid dates keep the stored text.
		{DecodeDate("D.+18801301..+00000000.."), "D.+18801301..+00000000.."},
		{DecodeGEDCOMDate("31 FEB 1880"), "31 FEB 1880"},
		// GEDCOM dates render in native form.
		{DecodeGEDCOMDate("ABT 1880"), "about 1880"},
		{DecodeGEDCOMDate("12 MAR 1880"), "1880-03-12"},
		{DecodeGEDCOMDate("BET 1880 AND 1885"), "between 1880 and 1885"},
		{DecodeGEDCOMDate("11 FEB 1750/51"), "1750/1751-02-11 (Julian)"},
		{DecodeGEDCOMDate("(sometime)"), "(sometime)"},
	} {
		if got := test.date.Display(); got != test.want {
			t.Errorf("%q displayed as %q, want %q", test.date.Raw, got, test.want)
		}
	}
}
