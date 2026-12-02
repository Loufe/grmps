package endpoint

import (
	"context"
	"slices"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource/schema"
)

// CapabilityReport compares the pinned contract with the live server: each
// side's versions and operation count, the operations and schemas that differ,
// the native field differences grmps knows of, and whether the server runs
// releases of the tested versions.
type CapabilityReport struct {
	Pinned struct {
		APIVersion    string `json:"api_version"`
		GrampsVersion string `json:"gramps_version"`
		Operations    int    `json:"operations"`
	} `json:"pinned"`
	Live struct {
		APIVersion           string `json:"api_version"`
		AdvertisedAPIVersion string `json:"advertised_api_version"`
		GrampsVersion        string `json:"gramps_version"`
		Operations           int    `json:"operations"`
		Server               any    `json:"server"`
	} `json:"live"`
	Operations struct {
		Missing []APIOperation `json:"missing"`
		Added   []string       `json:"added"`
	} `json:"operations"`
	Schemas struct {
		Missing []string              `json:"missing"`
		Added   []string              `json:"added"`
		Changed []schema.SchemaChange `json:"changed"`
	} `json:"schemas"`
	NativeFieldDifferences []schema.NativeFieldDifference `json:"native_field_differences"`
	TestedVersions         bool                           `json:"tested_versions"`
}

// Capabilities compares the live server's versions and advertised API
// document with the pinned contract. It only reads. Matching operations and
// schemas do not show that typed writes behave as verified: only one release
// of the pinned versions is exercised by the native contract suite.
func Capabilities(ctx context.Context, client *gramps.Client) (CapabilityReport, error) {
	var report CapabilityReport
	metadata, err := ServerMetadata(ctx, client)
	if err != nil {
		return report, err
	}
	response, err := client.Do(ctx, gramps.Request{Method: "GET", Path: "openapi.json", NoAuth: true})
	if err != nil {
		return report, err
	}
	comparison, err := schema.Compare(response.Body)
	if err != nil {
		return report, err
	}
	report.Operations.Missing, report.Operations.Added = []APIOperation{}, []string{}
	for _, key := range comparison.Pinned {
		if !slices.Contains(comparison.Live, key) {
			operation, _ := findAPIOperation(key)
			report.Operations.Missing = append(report.Operations.Missing, operation)
		}
	}
	for _, key := range comparison.Live {
		if !slices.Contains(comparison.Pinned, key) {
			report.Operations.Added = append(report.Operations.Added, key)
		}
	}
	liveAPI, liveGramps := metadata.Obj("gramps_webapi").Str("version"), metadata.Obj("gramps").Str("version")
	report.Pinned.APIVersion, report.Pinned.GrampsVersion, report.Pinned.Operations = schema.OpenAPIVersion, schema.GrampsVersion, len(comparison.Pinned)
	report.Live.APIVersion, report.Live.AdvertisedAPIVersion, report.Live.GrampsVersion, report.Live.Operations, report.Live.Server = liveAPI, comparison.Version, liveGramps, len(comparison.Live), metadata["server"]
	report.Schemas.Missing, report.Schemas.Added, report.Schemas.Changed = comparison.MissingSchemas, comparison.AddedSchemas, comparison.Changed
	report.NativeFieldDifferences = schema.NativeFieldDifferences()
	report.TestedVersions = gramps.SameMinor(liveAPI, schema.OpenAPIVersion) && gramps.SameMinor(comparison.Version, schema.OpenAPIVersion) && gramps.SameMinor(liveGramps, schema.GrampsVersion)
	return report, nil
}
