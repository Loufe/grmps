// Package nativecode decodes Gramps native type values and code tables.
package nativecode

import (
	"encoding/json"
	"strconv"
)

// TypeName reads a display name from a Gramps type: a string in record reads,
// or the custom name of the native object in write responses and history.
func TypeName(value any) string {
	switch value := value.(type) {
	case string:
		return value
	case map[string]any:
		name, _ := value["string"].(string)
		return name
	default:
		return ""
	}
}

// EventRole decodes Gramps EventRoleType values from native event references.
// The numeric constants match gramps/gen/lib/eventroletype.py.
func EventRole(value any) string {
	if name := TypeName(value); name != "" {
		if code, err := strconv.Atoi(name); err == nil {
			return eventRoleCode(code)
		}
		return name
	}
	switch value := value.(type) {
	case map[string]any:
		return EventRole(value["value"])
	case int:
		return eventRoleCode(value)
	case json.Number:
		code, err := strconv.Atoi(value.String())
		if err == nil {
			return eventRoleCode(code)
		}
	}
	return ""
}

func eventRoleCode(code int) string {
	names := [...]string{"Custom", "Primary", "Clergy", "Celebrant", "Aide", "Bride", "Groom", "Witness", "Family", "Informant", "Godparent", "Father", "Mother", "Parent", "Child", "Multiple birth", "Friend", "Neighbor", "Officiator"}
	if code < 0 || code >= len(names) {
		return "Unknown"
	}
	return names[code]
}

// GenderNames gives the display name of each native Person gender code.
var GenderNames = []string{"female", "male", "unknown", "other"}

// ConfidenceNames lists native Citation confidence codes 0-4 in order.
var ConfidenceNames = []string{"very low", "low", "normal", "high", "very high"}

// Gender names a native Person gender code, or returns "" for an unknown one.
func Gender(code string) string {
	n, err := strconv.Atoi(code)
	if err == nil && n >= 0 && n < len(GenderNames) {
		return GenderNames[n]
	}
	return ""
}
