package endpoint

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
)

func ArtifactID(id string) error {
	if !resource.PathSegment(id, "?#") {
		return errors.New("a native plugin ID without path components is required")
	}
	return nil
}

func ReportProfile(ctx context.Context, client *gramps.Client, id string) (resource.Object, error) {
	if err := ArtifactID(id); err != nil {
		return nil, err
	}
	response, err := client.Get(ctx, "reports/"+url.PathEscape(id), url.Values{"include_help": {"true"}})
	if err != nil {
		return nil, fmt.Errorf("report %q is unavailable; discover installed plugins with report list: %w", id, err)
	}
	profile, err := resource.DecodeJSON[resource.Object](response.Body, "server returned an invalid report profile")
	if err != nil {
		return nil, err
	}
	if profile.Str("id") != id {
		return nil, errors.New("server returned an inconsistent report profile")
	}
	return profile, nil
}

// ValidateReportOptions refuses "of" itself: the server answers it with a bare
// 422 that names no option (reports.py:145-146,171-172; see the
// misleading-refusals server gap).
func ValidateReportOptions(options resource.Object) error {
	for _, key := range slices.Sorted(maps.Keys(options)) {
		value := options[key]
		if key == "of" {
			return errors.New("server report output path 'of' cannot be supplied; use --output for the local download")
		}
		if _, ok := value.(string); !ok {
			return fmt.Errorf("report option %q must be a native string (numbers and booleans also use strings)", key)
		}
	}
	return nil
}

func reportParameters(profile, options resource.Object, locale string) (url.Values, error) {
	if err := ValidateReportOptions(options); err != nil {
		return nil, err
	}
	if options == nil {
		options = resource.Object{}
	}
	defaults, _, err := profile.ObjectField("options_dict")
	if err != nil {
		return nil, err
	}
	help, _, err := profile.ObjectField("options_help")
	if err != nil {
		return nil, err
	}
	for _, key := range slices.Sorted(maps.Keys(options)) {
		if _, ok := defaults[key]; !ok {
			if _, ok := help[key]; !ok {
				return nil, fmt.Errorf("unknown report option %q; inspect with %s", key, output.Command("report options", nil, profile.Str("id")))
			}
		}
	}
	data, err := resource.EncodeText(options)
	if err != nil {
		return nil, err
	}
	query := url.Values{"options": {data}}
	if locale != "" {
		query.Set("locale", locale)
	}
	return query, nil
}
