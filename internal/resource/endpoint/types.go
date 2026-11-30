package endpoint

import (
	"context"
	"fmt"
	"net/url"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

// TypeValuesPath addresses a catalog of native type values or one named datatype.
func TypeValuesPath(kind, datatype string) string {
	return "types/" + kind + "/" + url.PathEscape(datatype)
}

// TypeValues holds the selected default and custom type values.
type TypeValues struct {
	Default any `json:"default,omitempty"`
	Custom  any `json:"custom,omitempty"`
}

func DiscoverTypes(ctx context.Context, client *gramps.Client, kind, datatype string, localized bool) (TypeValues, error) {
	var result TypeValues
	found := 0
	kinds := []string{kind}
	if kind == "all" {
		kinds = []string{"default", "custom"}
	}
	for _, selection := range kinds {
		query := url.Values{}
		if selection == "default" && localized {
			query.Set("locale", "true")
		}
		target := &result.Custom
		if selection == "default" {
			target = &result.Default
		}
		resp, err := client.Get(ctx, TypeValuesPath(selection, datatype), query)
		if resource.IsNotFound(err) && kind == "all" {
			*target = []any{}
			continue
		}
		if err != nil {
			return TypeValues{}, err
		}
		if err := jsoninput.Decode(resp.Body, target); err != nil {
			return TypeValues{}, err
		}
		found++
	}
	if found == 0 {
		return TypeValues{}, fmt.Errorf("unknown datatype %s", datatype)
	}
	return result, nil
}
