package identity

import (
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// IdentityText is the comparison key for names and labels: Unicode case
// folding, canonical composition (NFC) and collapsed whitespace. Accents and
// punctuation remain significant; callers keep the original spelling.
func IdentityText(text string) string {
	return strings.Join(strings.Fields(norm.NFC.String(cases.Fold().String(text))), " ")
}
