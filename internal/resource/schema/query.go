package schema

import (
	_ "embed"
	"fmt"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/jsoninput"
)

const NativeQueryModelVersion = "0.5.4"

//go:embed query_model.json
var queryModelJSON []byte

// queryModel decodes a fresh, owned copy of the embedded native query model.
func queryModel() map[string]any {
	var model map[string]any
	if err := jsoninput.DecodeStrict(queryModelJSON, &model); err != nil {
		panic(err)
	}
	if model["api_version"] != OpenAPIVersion || model["query_model_version"] != NativeQueryModelVersion {
		panic("embedded native query model pins differ from the CLI")
	}
	return model
}

// Query discovers the registered native query namespaces offline. Columns
// are distinct from writable JSON fields; relationship hops reach one record,
// while collections are addressed by count/exists. Every returned value is owned.
func Query(kind Kind) (map[string]any, error) {
	model := queryModel()
	record := object(object(model["records"])[kind.Singular])
	if record == nil {
		return nil, fault.InvalidInput(fmt.Errorf("no native query model for %q", kind.Name))
	}
	return map[string]any{
		"resource": kind.Name, "native_type": kind.Singular,
		"api_version": model["api_version"], "gramps_version": model["gramps_version"], "query_model_version": model["query_model_version"],
		"columns": record["columns"], "relationships": record["relationships"], "collections": record["collections"], "operators": model["operators"],
	}, nil
}
