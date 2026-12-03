package resource

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/identity"
)

// NameIdentityEqual compares the identifying text, leaving display preferences,
// evidence and unknown fields on an existing name untouched.
func NameIdentityEqual(a, b Object) bool {
	for _, key := range []string{"first_name", "title", "suffix", "nick"} {
		if identity.IdentityText(a.Str(key)) != identity.IdentityText(b.Str(key)) {
			return false
		}
	}
	names := func(v Object) []string {
		out := []string{}
		for _, s := range List(v["surname_list"]) {
			out = append(out, identity.IdentityText(s.Str("prefix")+" "+s.Str("surname")+" "+s.Str("connector")))
		}
		return out
	}
	return slices.Equal(names(a), names(b))
}

// WithoutRedundantAlternateNames returns a filtered copy of the alternate-name
// list. The primary name must already carry every field the removed names supply.
func WithoutRedundantAlternateNames(person Object) ([]Object, int, error) {
	names, _, err := person.ObjectsField("alternate_names")
	if err != nil || len(names) == 0 {
		return names, 0, err
	}
	primary, _, err := person.ObjectField("primary_name")
	if err != nil || !HasPersonName(primary) {
		return names, 0, err
	}
	count := len(names)
	names = slices.DeleteFunc(names, func(name Object) bool { return redundantAlternateName(primary, name) })
	return names, count - len(names), nil
}

func redundantAlternateName(primary, alternate Object) bool {
	primary, alternate = maps.Clone(primary), maps.Clone(alternate)
	if alternate["nick"] == "" {
		delete(primary, "nick")
		delete(alternate, "nick")
	}
	for _, key := range []string{"citation_list", "note_list"} {
		if refs, ok := alternate[key].([]any); ok && len(refs) == 0 {
			delete(primary, key)
			delete(alternate, key)
		}
	}
	return reflect.DeepEqual(primary, alternate)
}

// AppendName returns a stable path within this guarded person. An existing
// primary name survives; a differing incoming primary becomes an alternate.
// Only additional evidence is merged into a name with agreeing identity text.
func AppendName(person Object, input Object) (string, error) {
	name, err := Clone(input)
	if err != nil {
		return "", err
	}
	current, _, err := person.ObjectField("primary_name")
	if err != nil {
		return "", err
	}
	if _, _, err := current.ObjectsField("surname_list"); err != nil {
		return "", err
	}
	if _, _, err := name.ObjectsField("surname_list"); err != nil {
		return "", err
	}
	path := "primary_name"
	switch {
	case current == nil || !HasPersonName(current):
		person["primary_name"] = map[string]any(name)
	case NameIdentityEqual(current, name):
		if err := mergeNameEvidence(current, name); err != nil {
			return "", err
		}
	default:
		names, _, err := person.ObjectsField("alternate_names")
		if err != nil {
			return "", err
		}
		for _, alternate := range names {
			if _, _, err := alternate.ObjectsField("surname_list"); err != nil {
				return "", err
			}
		}
		index := slices.IndexFunc(names, func(alternate Object) bool { return NameIdentityEqual(alternate, name) })
		if index < 0 {
			index = len(names)
			items, _, _ := person.ArrayField("alternate_names")
			person["alternate_names"] = append(items, map[string]any(name))
		} else if err := mergeNameEvidence(names[index], name); err != nil {
			return "", err
		}
		path = fmt.Sprintf("alternate_names.%d", index)
	}
	return path, nil
}

// mergeNameEvidence adds the incoming name's citations and notes to target.
func mergeNameEvidence(target, name Object) error {
	for _, field := range []string{"citation_list", "note_list"} {
		refs := []string{}
		items, _, err := name.ArrayField(field)
		if err != nil {
			return err
		}
		for _, v := range items {
			ref, ok := v.(string)
			if !ok {
				return fmt.Errorf("%s contains non-handle value", field)
			}
			refs = append(refs, ref)
		}
		if len(refs) > 0 {
			if err := EditHandleList(target, field, refs, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

func AppendURL(record Object, input Object) error {
	if _, _, err := record.ObjectsField("urls"); err != nil {
		return err
	}
	items, _, _ := record.ArrayField("urls")
	if !slices.ContainsFunc(items, func(v any) bool { obj, ok := v.(map[string]any); return ok && obj["path"] == input["path"] }) {
		copy, err := Clone(input)
		if err != nil {
			return err
		}
		record["urls"] = append(items, map[string]any(copy))
	}
	return nil
}

func HasPersonName(name Object) bool {
	if strings.TrimSpace(name.Str("first_name")) != "" {
		return true
	}
	parts, _, err := name.ObjectsField("surname_list")
	if err != nil {
		return false
	}
	for _, part := range parts {
		if strings.TrimSpace(part.Str("surname")) != "" {
			return true
		}
	}
	return false
}

// NewPersonName builds a Name of kind with given names and, when surname is
// nonempty, one primary surname.
func NewPersonName(given, surname, kind string) Object {
	surnames := []any{}
	if surname != "" {
		surnames = append(surnames, map[string]any{"_class": "Surname", "surname": surname, "primary": true})
	}
	return Object{"_class": "Name", "type": kind, "first_name": given, "surname_list": surnames}
}

// PrimarySurnameIndex returns the index of the surname marked primary, or 0.
func PrimarySurnameIndex(parts []Object) int {
	for i, part := range parts {
		if primary, _ := part["primary"].(bool); primary {
			return i
		}
	}
	return 0
}

// PersonAlias is an alternate name written as Given|Surname.
type PersonAlias struct{ Given, Surname string }

func (alias PersonAlias) String() string { return alias.Given + "|" + alias.Surname }

// ParsePersonAliases parses Given|Surname values, dropping repeats.
func ParsePersonAliases(values []string) ([]PersonAlias, error) {
	var aliases []PersonAlias
	for _, value := range values {
		given, surname, ok := strings.Cut(value, "|")
		given, surname = strings.TrimSpace(given), strings.TrimSpace(surname)
		if !ok || strings.Contains(surname, "|") || (given == "" && surname == "") {
			return nil, fmt.Errorf("alternate name %q must be Given|Surname", value)
		}
		if alias := (PersonAlias{given, surname}); !slices.Contains(aliases, alias) {
			aliases = append(aliases, alias)
		}
	}
	return aliases, nil
}

// EditPersonAliases removes alternate names matching remove, each of which
// must match at most one name, and appends Also Known As names for add that
// are not already present. Unchanged lists are left untouched.
func EditPersonAliases(person Object, add, remove []PersonAlias) error {
	// Name lists must contain objects; never discard unfamiliar/malformed values.
	names, _, err := person.ObjectsField("alternate_names")
	if err != nil {
		return err
	}
	keys := make([]PersonAlias, len(names))
	for i, name := range names {
		parts, _, err := name.ObjectsField("surname_list")
		if err != nil {
			return err
		}
		keys[i].Given = name.Str("first_name")
		if len(parts) > 0 {
			keys[i].Surname = parts[PrimarySurnameIndex(parts)].Str("surname")
		}
	}
	for _, alias := range remove {
		if matches := countAlias(keys, alias); matches > 1 {
			return fmt.Errorf("alternate name %q matches %d names; no update was sent", alias.String(), matches)
		}
	}
	kept := []Object{}
	changed := false
	for i, name := range names {
		if !slices.Contains(remove, keys[i]) {
			kept = append(kept, name)
		} else {
			changed = true
		}
	}
	for _, alias := range add {
		if !slices.Contains(keys, alias) {
			kept = append(kept, NewPersonName(alias.Given, alias.Surname, "Also Known As"))
			changed = true
		}
	}
	if changed {
		person["alternate_names"] = kept
	}
	return nil
}

func countAlias(keys []PersonAlias, alias PersonAlias) int {
	matches := 0
	for _, key := range keys {
		if key == alias {
			matches++
		}
	}
	return matches
}
