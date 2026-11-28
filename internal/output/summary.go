package output

import "github.com/Loufe/grmps/internal/resource"

// Default list and search output keeps a few readable fields per record.
// --keys, --omit-keys, --profile, --extend or --result record return the server's records.

func SummarizeSearch(result resource.Object) resource.Object {
	kind := result.Str("object_type")
	item := resource.Object{"handle": result["handle"]}
	if t, ok := resource.Find(kind); ok && result.Obj("object") != nil {
		item = t.Summary().Of(result.Obj("object"))
	}
	item["type"] = kind
	return item
}
