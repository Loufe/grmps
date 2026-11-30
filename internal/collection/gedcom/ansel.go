package gedcom

import (
	"fmt"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// anselRunes maps the bytes 0x80-0xFF of ANSEL (ANSI/NISO Z39.47) with the
// MARC-8 additions ß (0xC7) and € (0xC8) and the GEDCOM 5.5 extensions (0xBE,
// 0xBF, 0xCD-0xCF, 0xFC). Zero marks an undefined byte, including 0xFD, which
// GEDCOM leaves unused. Bytes 0xE0-0xFE are combining diacritics, which
// precede their base character.
// https://www.loc.gov/marc/specifications/codetables/ExtendedLatin.html
var anselRunes = [0x80]rune{
	0xA1 - 0x80: 'Ł', 0xA2 - 0x80: 'Ø', 0xA3 - 0x80: 'Đ', 0xA4 - 0x80: 'Þ', 0xA5 - 0x80: 'Æ', 0xA6 - 0x80: 'Œ',
	0xA7 - 0x80: 'ʹ', 0xA8 - 0x80: '·', 0xA9 - 0x80: '♭', 0xAA - 0x80: '®', 0xAB - 0x80: '±', 0xAC - 0x80: 'Ơ',
	0xAD - 0x80: 'Ư', 0xAE - 0x80: 'ʼ', 0xB0 - 0x80: 'ʻ', 0xB1 - 0x80: 'ł', 0xB2 - 0x80: 'ø', 0xB3 - 0x80: 'đ',
	0xB4 - 0x80: 'þ', 0xB5 - 0x80: 'æ', 0xB6 - 0x80: 'œ', 0xB7 - 0x80: 'ʺ', 0xB8 - 0x80: 'ı', 0xB9 - 0x80: '£',
	0xBA - 0x80: 'ð', 0xBC - 0x80: 'ơ', 0xBD - 0x80: 'ư', 0xBE - 0x80: '□', 0xBF - 0x80: '■', 0xC0 - 0x80: '°',
	0xC1 - 0x80: 'ℓ', 0xC2 - 0x80: '℗', 0xC3 - 0x80: '©', 0xC4 - 0x80: '♯', 0xC5 - 0x80: '¿', 0xC6 - 0x80: '¡',
	0xC7 - 0x80: 'ß', 0xC8 - 0x80: '€', 0xCD - 0x80: 'e', 0xCE - 0x80: 'o', 0xCF - 0x80: 'ß',
	0xE0 - 0x80: '\u0309', 0xE1 - 0x80: '\u0300', 0xE2 - 0x80: '\u0301', 0xE3 - 0x80: '\u0302', 0xE4 - 0x80: '\u0303', 0xE5 - 0x80: '\u0304',
	0xE6 - 0x80: '\u0306', 0xE7 - 0x80: '\u0307', 0xE8 - 0x80: '\u0308', 0xE9 - 0x80: '\u030C', 0xEA - 0x80: '\u030A', 0xEB - 0x80: '\uFE20',
	0xEC - 0x80: '\uFE21', 0xED - 0x80: '\u0315', 0xEE - 0x80: '\u030B', 0xEF - 0x80: '\u0310', 0xF0 - 0x80: '\u0327', 0xF1 - 0x80: '\u0328',
	0xF2 - 0x80: '\u0323', 0xF3 - 0x80: '\u0324', 0xF4 - 0x80: '\u0325', 0xF5 - 0x80: '\u0333', 0xF6 - 0x80: '\u0332', 0xF7 - 0x80: '\u0326',
	0xF8 - 0x80: '\u031C', 0xF9 - 0x80: '\u032E', 0xFA - 0x80: '\uFE22', 0xFB - 0x80: '\uFE23', 0xFC - 0x80: '\u0338',
	0xFE - 0x80: '\u0313',
}

// decodeANSEL converts ANSEL to NFC UTF-8. ASCII passes through; each run of
// diacritics follows its base character, as Unicode requires. Undefined bytes
// and diacritics without a graphic base character (at a line end or the end
// of input) are rejected rather than replaced.
func decodeANSEL(text []byte) ([]byte, error) {
	out := make([]byte, 0, len(text)+len(text)/4)
	var marks []rune
	combined, line := false, 1
	for i, b := range text {
		r := rune(b)
		if b >= 0x80 {
			if r = anselRunes[b-0x80]; r == 0 {
				return nil, fmt.Errorf("undefined byte 0x%02X on line %d of GEDCOM ANSEL input", b, line)
			}
			if b >= 0xE0 {
				marks, combined = append(marks, r), true
				continue
			}
		}
		if len(marks) != 0 && (b < ' ' || b == 0x7f) {
			return nil, fmt.Errorf("GEDCOM ANSEL diacritic on line %d has no base character", line)
		}
		out = utf8.AppendRune(out, r)
		for _, mark := range marks {
			out = utf8.AppendRune(out, mark)
		}
		marks = marks[:0]
		if b == '\n' || b == '\r' && (i+1 == len(text) || text[i+1] != '\n') {
			line++
		}
	}
	if len(marks) != 0 {
		return nil, fmt.Errorf("GEDCOM ANSEL diacritic on line %d has no base character", line)
	}
	if !combined {
		return out, nil
	}
	return norm.NFC.Bytes(out), nil
}
