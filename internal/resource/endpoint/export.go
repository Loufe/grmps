package endpoint

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
)

const ExportOptionsPath = "/api/exporters/{extension}/file"

func ExporterProfile(ctx context.Context, client *gramps.Client, extension string) (resource.Object, error) {
	if err := ArtifactID(extension); err != nil {
		return nil, err
	}
	response, err := client.Get(ctx, "exporters/"+url.PathEscape(extension), nil)
	if err != nil {
		return nil, fmt.Errorf("exporter %q is unavailable; inspect export list and the server API version: %w", extension, err)
	}
	profile, err := resource.DecodeJSON[resource.Object](response.Body, "server returned an invalid exporter profile")
	if err != nil {
		return nil, err
	}
	if profile.Str("extension") != extension {
		return nil, errors.New("server returned an inconsistent exporter profile")
	}
	return profile, nil
}

func ValidateExportSelection(options resource.Object, person string) error {
	if person != "" && (options["gramps_id"] != nil || options["handle"] != nil) {
		return errors.New("--for-person conflicts with gramps_id/handle in --options")
	}
	query, err := resource.EncodeQueryOptions(options)
	if err != nil {
		return err
	}
	filter, anchor := query.Get("person"), person != "" || query.Get("gramps_id") != "" || query.Get("handle") != ""
	if filter != "" && !anchor {
		return errors.New("person filters require --for-person or native gramps_id/handle")
	}
	if filter == "" && anchor {
		return errors.New("person selection requires --person-filter")
	}
	if sequence, ok := options["sequence"]; ok && sequence != nil {
		for _, name := range strings.Split(query.Get("sequence"), ",") {
			if !slices.Contains([]string{"privacy", "living", "person", "event", "note", "reference"}, name) {
				return fmt.Errorf("unknown export filter stage %q", name)
			}
		}
	}
	return nil
}

func exportParameters(ctx context.Context, lookup *resource.Lookup, options resource.Object, person string) (url.Values, error) {
	if err := ValidateExportSelection(options, person); err != nil {
		return nil, err
	}
	options, err := resource.Clone(options)
	if err != nil {
		return nil, err
	}
	if options == nil {
		options = resource.Object{}
	}
	if person != "" {
		record, err := lookup.Find(ctx, resource.People, person)
		if err != nil {
			return nil, err
		}
		options["gramps_id"] = record.Str("gramps_id")
	}
	return resource.EncodeQueryOptions(options)
}
