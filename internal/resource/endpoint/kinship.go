package endpoint

import (
	"context"
	"fmt"
	"net/url"
	"strconv"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
)

type KinshipOptions struct {
	Depth               int
	Locale              string
	All, Ancestors, Raw bool
}

// KinshipReport names how two people are related within depth generations:
// the closest relationship and, when every relationship was requested, each
// of them and their common ancestors.
type KinshipReport struct {
	First           resource.Object   `json:"first"`
	Second          resource.Object   `json:"second"`
	SamePerson      bool              `json:"same_person"`
	Found           bool              `json:"found"`
	Closest         resource.Object   `json:"closest"`
	Depth           int               `json:"depth"`
	AllRequested    bool              `json:"all_requested"`
	Locale          string            `json:"locale"`
	Relationships   []resource.Object `json:"relationships,omitzero"`
	Count           *int              `json:"count,omitempty"`
	CommonAncestors []resource.Object `json:"common_ancestors,omitzero"`
}

// Kinship preserves the native calculator's names and multiple relationship
// paths. Its generation bound is explicit; absence within that bound does not
// establish that two people have no relationship beyond it.
func Kinship(ctx context.Context, client *gramps.Client, first, second string, options KinshipOptions) (KinshipReport, error) {
	lookup := resource.NewLookup(client)
	people := resource.People
	if err := lookup.Resolve(ctx, people, []string{first, second}); err != nil {
		return KinshipReport{}, err
	}
	origin, err := lookup.Find(ctx, people, first)
	if err != nil {
		return KinshipReport{}, err
	}
	other, err := lookup.Find(ctx, people, second)
	if err != nil {
		return KinshipReport{}, err
	}
	path := "relations/" + url.PathEscape(origin.Str("handle")) + "/" + url.PathEscape(other.Str("handle"))
	query := url.Values{"depth": {strconv.Itoa(options.Depth)}}
	if options.Locale != "" {
		query.Set("locale", options.Locale)
	}
	response, err := client.Get(ctx, path, query)
	if err != nil {
		return KinshipReport{}, fmt.Errorf("native kinship calculation failed: %w", err)
	}
	closest, err := resource.DecodeJSON[resource.Object](response.Body, "native kinship endpoint returned an invalid relationship object")
	if err != nil {
		return KinshipReport{}, err
	}
	if _, ok := closest["relationship_string"].(string); !ok {
		return KinshipReport{}, fmt.Errorf("native kinship result omitted its relationship_string")
	}
	found := closest.Str("relationship_string") != "" || origin.Str("handle") == other.Str("handle")
	result := KinshipReport{First: resource.PersonSummary(origin), Second: resource.PersonSummary(other), SamePerson: origin.Str("handle") == other.Str("handle"), Found: found, Closest: closest, Depth: options.Depth, AllRequested: options.All, Locale: options.Locale}
	if !options.All {
		return result, nil
	}
	response, err = client.Get(ctx, path+"/all", query)
	if err != nil {
		return KinshipReport{}, fmt.Errorf("native all-relationships calculation failed: %w", err)
	}
	relationships, err := resource.DecodeJSON[[]resource.Object](response.Body, "native all-relationships endpoint returned an invalid array")
	if err != nil {
		return KinshipReport{}, err
	}
	ancestorHandles, err := addKinshipRelationships(&result, relationships)
	if err != nil {
		return KinshipReport{}, err
	}
	if options.Ancestors {
		records, err := lookup.CopyRecords(ctx, people, ancestorHandles)
		if err != nil {
			return KinshipReport{}, err
		}
		ancestors := []resource.Object{}
		for _, person := range records {
			if options.Raw {
				ancestors = append(ancestors, person)
			} else {
				ancestors = append(ancestors, resource.PersonSummary(person))
			}
		}
		result.CommonAncestors = ancestors
	}
	return result, nil
}

func addKinshipRelationships(result *KinshipReport, relationships []resource.Object) ([]string, error) {
	ancestorHandles := []string{}
	entries := []resource.Object{}
	for _, relationship := range relationships {
		if len(relationship) == 0 {
			continue
		} // Native no-relationship sentinel.
		if _, ok := relationship["relationship_string"].(string); !ok {
			return nil, fmt.Errorf("native relationship omitted its name")
		}
		entries = append(entries, relationship)
		if relationship.Str("relationship_string") != "" {
			result.Found = true
		}
		ancestors, present, err := relationship.HandlesField("common_ancestors")
		if err != nil {
			return nil, fmt.Errorf("native relationship: %w", err)
		}
		if !present {
			return nil, fmt.Errorf("native relationship omitted common_ancestors")
		}
		ancestorHandles = append(ancestorHandles, ancestors...)
	}
	count := len(entries)
	result.Relationships, result.Count = entries, &count
	return ancestorHandles, nil
}
