package collection

import (
	"strings"

	"github.com/Loufe/grmps/internal/dates"
)

// OriginalDatePrefix starts the evidence line an import writes when the
// native date cannot hold a collection date's original value.
const OriginalDatePrefix = "Original date: "

// OriginalDate decodes the raw value after OriginalDatePrefix as imports write
// it: a RootsMagic Date column code or a GEDCOM date expression. It returns nil
// for a Gramps XML element and for any value the native date holds only as
// text, so a match with an owner's date is never a guess.
func OriginalDate(raw string) map[string]any {
	if strings.HasPrefix(raw, "<") {
		return nil
	}
	date := DecodeGEDCOMDate(raw)
	if nativeDate.MatchString(raw) {
		date = DecodeDate(raw)
	}
	native, reason, err := date.Native()
	if err != nil || reason != "" || dates.TextOnly(native) || dates.DateText(native) == "" {
		return nil
	}
	return native
}
