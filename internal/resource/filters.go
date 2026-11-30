package resource

import (
	"errors"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/jsoninput"
)

// FilterRule and InlineFilter build the filters the CLI generates itself.
type FilterRule struct {
	Name   string `json:"name"`
	Values []any  `json:"values"`
	Regex  bool   `json:"regex,omitempty"`
}
type InlineFilter struct {
	Function string       `json:"function,omitempty"`
	Invert   bool         `json:"invert,omitempty"`
	Rules    []FilterRule `json:"rules"`
}

// FilterInput decodes one JSON filter object with exact numbers, keeping every
// field; anything else is invalid input. The server checks the filter schema,
// including nested sub-filters, namespace bridges and rules without values.
func FilterInput(body []byte) (Object, error) {
	if err := jsoninput.Validate(body); err != nil {
		return nil, fault.InvalidInput(err)
	}
	var filter Object
	if jsoninput.Decode(body, &filter) != nil || filter == nil {
		return nil, fault.InvalidInput(errors.New("filter must be a JSON object"))
	}
	return filter, nil
}
