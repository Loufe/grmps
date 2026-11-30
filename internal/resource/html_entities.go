package resource

import (
	"html"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// htmlEntity matches only semicolon-terminated character references. Legacy
// HTML also decodes some names without a semicolon ("&copy 1900"); such text is
// left alone because it is as likely to be literal content as escaping.
var htmlEntity = regexp.MustCompile(`&(?:#[0-9]{1,7}|#[xX][0-9a-fA-F]{1,6}|[A-Za-z][A-Za-z0-9]{1,31});`)

// HTMLEntity is one terminated HTML character reference, located by byte
// offsets in the scanned text.
type HTMLEntity struct {
	Start, End int
	Decoded    string
}

// HTMLEntities returns the terminated named, decimal and hexadecimal character
// references that decode completely. A named reference that only decodes by a
// legacy prefix ("&notit;") and a numeric reference outside Unicode scalar
// values are not entities.
func HTMLEntities(text string) []HTMLEntity {
	entities := []HTMLEntity{}
	for _, match := range htmlEntity.FindAllStringIndex(text, -1) {
		entity := text[match[0]:match[1]]
		if decoded, ok := decodeHTMLEntity(entity); ok {
			entities = append(entities, HTMLEntity{Start: match[0], End: match[1], Decoded: decoded})
		}
	}
	return entities
}

func decodeHTMLEntity(entity string) (string, bool) {
	if number, ok := strings.CutPrefix(entity[1:len(entity)-1], "#"); ok {
		base := 10
		if digits, hex := strings.CutPrefix(strings.ToLower(number), "x"); hex {
			number, base = digits, 16
		}
		code, err := strconv.ParseUint(number, base, 32)
		if err != nil || code == 0 || code > utf8.MaxRune || code >= 0xD800 && code <= 0xDFFF {
			return "", false
		}
	}
	decoded := html.UnescapeString(entity)
	// A prefix decode keeps the rest of the name and its semicolon.
	if decoded == entity || strings.HasSuffix(decoded, ";") && utf8.RuneCountInString(decoded) > 1 {
		return "", false
	}
	return decoded, true
}

// DecodeHTMLEntities decodes each terminated character reference once.
func DecodeHTMLEntities(text string) string {
	entities := HTMLEntities(text)
	if len(entities) == 0 {
		return text
	}
	var out strings.Builder
	last := 0
	for _, entity := range entities {
		out.WriteString(text[last:entity.Start])
		out.WriteString(entity.Decoded)
		last = entity.End
	}
	out.WriteString(text[last:])
	return out.String()
}
