package schema

import (
	_ "embed"
	"fmt"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/jsoninput"
)

const NativeQueryModelVersion = "0.5.12"

//go:embed query_model.json
var queryModelJSON []byte

type queryRecord struct {
	Collections   []map[string]any `json:"collections"`
	Columns       []map[string]any `json:"columns"`
	Relationships []map[string]any `json:"relationships"`
}

type queryCatalog struct {
	APIVersion   string                 `json:"api_version"`
	Gramps       string                 `json:"gramps_version"`
	ModelVersion string                 `json:"query_model_version"`
	Records      map[string]queryRecord `json:"records"`
}

// QuerySchema describes the columns and links available to the native query grammar.
type QuerySchema struct {
	APIVersion    string           `json:"api_version"`
	Collections   []map[string]any `json:"collections"`
	Columns       []map[string]any `json:"columns"`
	GrampsVersion string           `json:"gramps_version"`
	NativeType    string           `json:"native_type"`
	ModelVersion  string           `json:"query_model_version"`
	Relationships []map[string]any `json:"relationships"`
	Resource      string           `json:"resource"`
}

// Query discovers the registered native query namespaces offline. Columns
// are distinct from writable JSON fields; relationship hops reach one record,
// while collections are addressed by count/exists. Every returned value is owned.
func Query(kind Kind) (QuerySchema, error) {
	var model queryCatalog
	if err := jsoninput.DecodeStrict(queryModelJSON, &model); err != nil {
		panic(err)
	}
	if !releaseOf(model.APIVersion, OpenAPIVersion) || !releaseOf(model.Gramps, GrampsVersion) || model.ModelVersion != NativeQueryModelVersion {
		panic("embedded native query model pins differ from the CLI")
	}
	record, ok := model.Records[kind.Singular]
	if !ok {
		return QuerySchema{}, fault.InvalidInput(fmt.Errorf("no native query model for %q", kind.Name))
	}
	return QuerySchema{APIVersion: OpenAPIVersion, Collections: record.Collections, Columns: record.Columns,
		GrampsVersion: GrampsVersion, NativeType: kind.Singular, ModelVersion: model.ModelVersion,
		Relationships: record.Relationships, Resource: kind.Name}, nil
}
