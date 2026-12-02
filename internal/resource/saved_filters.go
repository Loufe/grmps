package resource

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
)

var filterInteger = regexp.MustCompile(`^-?[0-9]+$`)

// ValidateFilterName refuses names that path routes cannot reach (slash, CR,
// LF or NUL) or that Gramps' filter file stores as empty: it strips names on
// save.
func ValidateFilterName(name string) error {
	if strings.TrimSpace(name) == "" || !PathSegment(name, "\x00\r\n") {
		return fault.InvalidInput(fmt.Errorf("filter name must be nonempty and contain no slash, newline or NUL"))
	}
	return nil
}

// FilterCatalog retains complete native definitions for conflict checks and
// readback, including unrelated filters that a cascading deletion could affect.
func FilterCatalog(ctx context.Context, client *gramps.Client) (Object, error) {
	catalog, err := ReadJSON[Object](ctx, client, "filters/", nil, "native filter catalog must be an object")
	if err != nil {
		return nil, err
	}
	for _, namespace := range slices.Sorted(maps.Keys(catalog)) {
		group := catalog.Obj(namespace)
		for _, key := range []string{"filters", "rules"} {
			if _, found, err := group.ObjectsField(key); err != nil || !found {
				return nil, fmt.Errorf("native %s filter catalog omitted or malformed %s", namespace, key)
			}
		}
		seen := map[string]bool{}
		for _, filter := range List(group["filters"]) {
			name := filter.Str("name")
			if seen[name] {
				return nil, fmt.Errorf("native %s filter catalog has a duplicate name", namespace)
			}
			seen[name] = true
			if _, found, err := filter.ObjectsField("rules"); err != nil || !found {
				return nil, fmt.Errorf("native filter %s/%s omitted or malformed rules", namespace, name)
			}
		}
	}
	return catalog, nil
}

func FindSavedFilter(catalog Object, namespace, name string) Object {
	for _, filter := range List(catalog.Obj(namespace)["filters"]) {
		if filter.Str("name") == name {
			return filter
		}
	}
	return nil
}

func filterRuleDefinition(catalog Object, namespace, name string) Object {
	for _, rule := range List(catalog.Obj(namespace)["rules"]) {
		if rule.Str("rule") == name {
			return rule
		}
	}
	return nil
}

// filterValueString converts a scalar rule value to the exact text sent. Other
// values are left unchanged for the server's 422 (filters.py:497-505).
func filterValueString(value any) (string, bool) {
	switch value := value.(type) {
	case string:
		return value, true
	case json.Number:
		return value.String(), true
	case bool:
		if value {
			return "1", true
		}
		return "0", true
	default:
		return "", false
	}
}

// filterFlagCoerced reports a filter or rule flag the schema's Boolean would
// coerce or reject rather than store: strings and numbers. Null and other
// types fail its 422 and are left to it.
func filterFlagCoerced(value any) bool {
	switch value.(type) {
	case string, json.Number:
		return true
	default:
		return false
	}
}

// NormalizeSavedFilter fills the defaults the catalog reads back and checks
// what the server's save would silently change or store unusable (see the
// saved-filter server gap): it discards a namespace, coerces truthy strings to
// booleans, ignores extra values, passes missing ones, turns numbers into
// Python's text and checks neither parameter types nor referenced filters.
// Parameters are sent as exact strings. The schema itself (function, nonempty
// rules, rule names, null and non-scalar values, unknown fields) is left to the
// server's 422.
func NormalizeSavedFilter(catalog Object, namespace string, filter Object) (Object, error) {
	value, err := Clone(filter)
	if err != nil {
		return nil, err
	}
	if _, found := value["namespace"]; found {
		return nil, fault.InvalidInput(errors.New("saved filters cannot bridge namespaces; the server discards a saved namespace"))
	}
	for key, fallback := range map[string]any{"comment": "", "function": "and", "invert": false} {
		if _, found := value[key]; !found {
			value[key] = fallback
		}
	}
	if filterFlagCoerced(value["invert"]) {
		return nil, fault.InvalidInput(errors.New("filter invert must be boolean; the server coerces other values"))
	}
	rules, _, err := value.ObjectsField("rules")
	if err != nil {
		// The server's schema rejects non-object rules.
		return value, nil
	}
	for index, rule := range rules {
		if err := normalizeSavedFilterRule(catalog, namespace, index, rule); err != nil {
			return nil, err
		}
	}
	return value, nil
}

func normalizeSavedFilterRule(catalog Object, namespace string, index int, rule Object) error {
	name, ok := rule["name"].(string)
	if !ok || name == "" {
		// The schema requires a nonempty rule name, so a sub-filter fails too.
		return nil
	}
	definition := filterRuleDefinition(catalog, namespace, name)
	if definition == nil {
		return fault.InvalidInput(fmt.Errorf("rules[%d]: rule %q is unavailable for %s; saved filters hold flat named rules (inspect with %s)", index, name, namespace, output.Command("filters rules", nil, namespace)))
	}
	labels, found, err := definition.ArrayField("labels")
	if err != nil || !found {
		return fmt.Errorf("native rule %s omitted argument labels", name)
	}
	parameters, found, err := rule.ArrayField("values")
	if err != nil || !found || len(parameters) != len(labels) {
		return fault.InvalidInput(fmt.Errorf("rules[%d] %s requires %d values in label order %v", index, name, len(labels), labels))
	}
	if _, found := rule["regex"]; !found {
		rule["regex"] = false
	}
	if filterFlagCoerced(rule["regex"]) {
		return fault.InvalidInput(errors.New("rule regex must be boolean; the server coerces other values"))
	}
	types, _, err := definition.ObjectsField("types")
	if err != nil || len(types) != 0 && len(types) != len(labels) {
		return fmt.Errorf("native rule %s has malformed argument types", name)
	}
	for i, parameter := range parameters {
		text, ok := filterValueString(parameter)
		if !ok {
			continue
		}
		if len(types) > 0 {
			text, err = validateFilterParameter(catalog, text, types[i])
			if err != nil {
				return fmt.Errorf("rule %s argument %d (%v): %w", name, i+1, labels[i], err)
			}
		}
		parameters[i] = text
	}
	return nil
}

func validateFilterParameter(catalog Object, value string, parameter Object) (string, error) {
	switch parameter.Str("type") {
	case "", "text", "date", "datetime", "id", "tag", "gramps_type", "goql":
		// Native evaluation checks its own date, regex and GOQL grammars.
	case "boolean":
		switch value {
		case "1", "true":
			return "1", nil
		case "0", "false":
			return "0", nil
		default:
			return "", fault.InvalidInput(errors.New("expected boolean true/false or 1/0"))
		}
	case "integer":
		number, valid := new(big.Int).SetString(value, 10)
		if !valid || !filterInteger.MatchString(value) {
			return "", fault.InvalidInput(errors.New("expected an integer"))
		}
		for _, key := range []string{"min", "max"} {
			if raw, found := parameter[key]; found {
				bound, valid := new(big.Int).SetString(fmt.Sprint(raw), 10)
				if !valid {
					return "", fmt.Errorf("native parameter has a malformed %s bound", key)
				}
				if key == "min" && number.Cmp(bound) < 0 || key == "max" && number.Cmp(bound) > 0 {
					return "", fault.InvalidInput(fmt.Errorf("integer must satisfy %s %v", key, raw))
				}
			}
		}
	case "select":
		options, found, err := parameter.ObjectsField("options")
		if err != nil || !found {
			return "", fmt.Errorf("native parameter omitted allowed options")
		}
		for _, option := range options {
			if option.Str("value") == value {
				return value, nil
			}
		}
		return "", fault.InvalidInput(errors.New("value is not a native selection option"))
	case "filter":
		kind, ok := Find(strings.ToLower(parameter.Str("namespace")))
		if !ok || FindSavedFilter(catalog, kind.Name, value) == nil {
			return "", fault.InvalidInput(fmt.Errorf("referenced %s filter %q does not exist", parameter.Str("namespace"), value))
		}
	default:
		return "", fmt.Errorf("unsupported native parameter type %q", parameter.Str("type"))
	}
	return value, nil
}

// SavedFilterRef names a saved filter by its namespace and name.
type SavedFilterRef struct{ Namespace, Name string }

// SavedFilterReferences uses native type metadata for cross-namespace edges.
func SavedFilterReferences(catalog Object, namespace string, filter Object) []SavedFilterRef {
	edges := []SavedFilterRef{}
	for _, rule := range List(filter["rules"]) {
		definition := filterRuleDefinition(catalog, namespace, rule.Str("name"))
		values, _, _ := rule.ArrayField("values")
		for index, parameter := range List(definition["types"]) {
			if parameter.Str("type") == "filter" && index < len(values) {
				kind, ok := Find(strings.ToLower(parameter.Str("namespace")))
				if !ok {
					continue
				}
				edges = append(edges, SavedFilterRef{Namespace: kind.Name, Name: fmt.Sprint(values[index])})
			}
		}
	}
	return edges
}

func ValidateSavedFilterCycles(catalog Object, namespace string, proposed Object) error {
	visiting, done := map[string]bool{}, map[string]bool{}
	var walk func(string, string) error
	walk = func(ns, name string) error {
		key := ns + "/" + name
		if visiting[key] {
			return fmt.Errorf("saved filters contain a reference cycle through %s", key)
		}
		if done[key] {
			return nil
		}
		visiting[key] = true
		filter := FindSavedFilter(catalog, ns, name)
		if ns == namespace && name == proposed.Str("name") {
			filter = proposed
		}
		for _, edge := range SavedFilterReferences(catalog, ns, filter) {
			if err := walk(edge.Namespace, edge.Name); err != nil {
				return err
			}
		}
		delete(visiting, key)
		done[key] = true
		return nil
	}
	return fault.InvalidInput(walk(namespace, proposed.Str("name")))
}

func namedFilterRevision(ctx context.Context, client *gramps.Client, namespace, name string) (string, error) {
	catalog, err := FilterCatalog(ctx, client)
	if err != nil {
		return "", err
	}
	if FindSavedFilter(catalog, namespace, name) == nil {
		return "", fmt.Errorf("saved filter %s/%s does not exist", namespace, name)
	}
	definitions := Object{}
	for _, ns := range slices.Sorted(maps.Keys(catalog)) {
		filters := List(catalog.Obj(ns)["filters"])
		slices.SortFunc(filters, func(a, b Object) int { return strings.Compare(a.Str("name"), b.Str("name")) })
		definitions[ns] = filters
	}
	return Digest(definitions)
}

// bindNamedFilterRead prevents stale collection responses after a filter edit.
// The pinned API keys its cache by query arguments and database changes; editing
// custom_filters.xml does not change that database timestamp. Its native filter
// argument takes precedence over rules. Include a valid, always-true inline
// rule whose expression carries the filter catalog revision in the cache key.
// All definitions participate because native rules can reference other filters.
func bindNamedFilterRead(ctx context.Context, client *gramps.Client, path string, query url.Values) (url.Values, func() error, error) {
	finish := func() error { return nil }
	if query.Get("filter") == "" {
		return query, finish, nil
	}
	if query.Get("rules") != "" {
		return nil, nil, fmt.Errorf("named --filter and inline --filter-rules are mutually exclusive")
	}
	namespace := strings.Trim(path, "/")
	if kind, ok := Find(namespace); !ok || kind.Name != namespace || kind == Tags {
		return query, finish, nil
	}
	revision, err := namedFilterRevision(ctx, client, namespace, query.Get("filter"))
	if err != nil {
		return nil, nil, err
	}
	expression := fmt.Sprintf("handle != '%s' or handle == '%s'", revision, revision)
	body, err := EncodeText(InlineFilter{Function: "and", Rules: []FilterRule{{Name: "MatchesQuery", Values: []any{expression}}}})
	if err != nil {
		return nil, nil, err
	}
	request := maps.Clone(query)
	request.Set("rules", body)
	finish = func() error {
		current, err := namedFilterRevision(ctx, client, namespace, query.Get("filter"))
		if err != nil {
			return err
		}
		if current != revision {
			return fault.Conflict(errors.New("saved filter definitions changed during the read; repeat inspection"))
		}
		return nil
	}
	return request, finish, nil
}
