package resource

// TagFilter selects records carrying one native tag.
func TagFilter(tag string) InlineFilter {
	return InlineFilter{Function: "and", Rules: []FilterRule{{Name: "HasTag", Values: []any{tag}}}}
}

// FilterRulesPatch converts an inline filter into a saved-filter patch that
// replaces its rules, function and invert together.
func FilterRulesPatch(body []byte) (Object, error) {
	patch, err := FilterInput(body)
	if err != nil {
		return nil, err
	}
	if _, found := patch["function"]; !found {
		patch["function"] = "and"
	}
	if _, found := patch["invert"]; !found {
		patch["invert"] = false
	}
	return patch, nil
}
