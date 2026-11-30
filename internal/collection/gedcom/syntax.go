package gedcom

import (
	"fmt"
	"strings"
)

// parseLine reads LEVEL [XREF] TAG [PAYLOAD]. Extra pre-tag spaces are flagged
// for version-specific review. After the tag only one delimiter is consumed,
// preserving the payload.
// https://gedcom.io/specifications/FamilySearchGEDCOMv7.html#lines
func parseLine(line string, number int) (*node, error) {
	invalid := func(part string) (*node, error) {
		return nil, fmt.Errorf("invalid GEDCOM %s on line %d", part, number)
	}
	levelText, rest, present := strings.Cut(line, " ")
	if !present || levelText == "" || len(levelText) > 2 || len(levelText) > 1 && levelText[0] == '0' {
		return invalid("level")
	}
	level := 0
	for _, digit := range levelText {
		if digit < '0' || digit > '9' {
			return invalid("level")
		}
		level = level*10 + int(digit-'0')
	}
	n := &node{Level: level, Line: number}
	structural := func(rest string) string {
		trimmed := strings.TrimLeft(rest, " ")
		if trimmed != rest {
			n.nonstandardSpacing = true
		}
		return trimmed
	}
	rest = structural(rest)
	tag, value, _ := strings.Cut(rest, " ")
	if strings.HasPrefix(rest, "@") {
		closing := strings.IndexByte(rest[1:], '@') + 1
		if closing == 0 || !isXRef(rest[:closing+1], 5) {
			return invalid("xref")
		}
		n.XRef = rest[:closing+1]
		if closing+1 >= len(rest) || rest[closing+1] != ' ' {
			return invalid("tag")
		}
		tag, value, _ = strings.Cut(structural(rest[closing+2:]), " ")
	}
	if !validTag(tag) {
		return invalid("tag")
	}
	n.Tag, n.Value = tag, value
	return n, nil
}

// GEDCOM 5.5.1 permits printable punctuation and spaces after the first ASCII
// alphanumeric character (including underscore). GEDCOM 7 limits identifiers
// to uppercase letters, digits and underscores; lowercase letters remain
// accepted for exporter tolerance. Both consume the entire value.
// https://gedcom.io/specifications/ged551.pdf, grammar on pages 12-14.
func isXRef(value string, major int) bool {
	if len(value) < 3 || value[0] != '@' || value[len(value)-1] != '@' {
		return false
	}
	if major == 5 {
		if !identifierCharacter(value[1]) {
			return false
		}
		for i := 2; i < len(value)-1; i++ {
			if value[i] == '@' || value[i] < ' ' || value[i] == 0x7f {
				return false
			}
		}
		return true
	}
	for i := 1; i < len(value)-1; i++ {
		if !identifierCharacter(value[i]) {
			return false
		}
	}
	return true
}

func identifierCharacter(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_'
}

func validTag(tag string) bool {
	if tag == "" || tag == "_" || tag[0] >= '0' && tag[0] <= '9' {
		return false
	}
	for i := range len(tag) {
		if !identifierCharacter(tag[i]) {
			return false
		}
	}
	return true
}

func unescapeLeadingAt(value string) string {
	if strings.HasPrefix(value, "@@") {
		return value[1:]
	}
	return value
}
