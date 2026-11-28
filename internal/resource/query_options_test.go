package resource

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/fault"
)

func isInvalidInput(err error) bool {
	var domain *fault.Error
	return errors.As(err, &domain) && domain.Code == fault.InvalidInputCode
}

// TestEncodeQueryOptionsEncodesOnly leaves names and values to the server
// and rejects only what a query string cannot carry.
func TestEncodeQueryOptionsEncodesOnly(t *testing.T) {
	cases := []struct {
		key     string
		value   any
		want    string
		invalid string
	}{
		{"before", json.Number("1700000000.25"), "1700000000.25", ""},
		{"after", json.Number("-1e3"), "-1e3", ""},
		{"pagesize", json.Number("0"), "0", ""},
		{"strip", true, "true", ""},
		{"unknown_option", "x", "x", ""},
		{"role", []any{json.Number("-2"), json.Number("-1")}, "-2,-1", ""},
		{"role", []any{}, "", ""},
		{"keys", []string{"handle", "gramps_id"}, "handle,gramps_id", ""},
		{"keys", []any{"a,b"}, "", "comma-free"},
		{"keys", []any{""}, "", "comma-free"},
		{"after", nil, "", "cannot be null"},
		{"profile", map[string]any{"self": true}, "", "string, number or boolean"},
	}
	for _, test := range cases {
		query, err := EncodeQueryOptions(Object{test.key: test.value})
		if test.invalid != "" {
			if !isInvalidInput(err) || !strings.Contains(err.Error(), test.invalid) {
				t.Errorf("%s=%v error = %v, want %q", test.key, test.value, err, test.invalid)
			}
			continue
		}
		if err != nil || query.Get(test.key) != test.want || (test.want == "" && query.Has(test.key)) {
			t.Errorf("%s=%v encoded %v, %v; want %q", test.key, test.value, query, err, test.want)
		}
	}
}
