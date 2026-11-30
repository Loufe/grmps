package endpoint

import (
	"context"
	"errors"
	"fmt"
	"net/url"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

// ObjectHistory resolves a record reference and reads its native change history.
func ObjectHistory(ctx context.Context, client *gramps.Client, ref string) (*gramps.Response, error) {
	kind, record, err := resource.NewLookup(client).Target(ctx, ref)
	if err != nil {
		return nil, err
	}
	return objectHistory(ctx, client, kind, record.Str("handle"), url.Values{"old": {"true"}, "new": {"true"}})
}

func objectHistory(ctx context.Context, client *gramps.Client, kind resource.Type, handle string, query url.Values) (*gramps.Response, error) {
	return client.Get(ctx, "transactions/history/objects/"+resource.Class(kind)+"/"+url.PathEscape(handle), query)
}

// NativeRawRecord reads the native state used by desktop synchronization and
// the server's old_unchanged comparison. Object endpoints flatten Gramps enums
// and expose computed properties, so their JSON is a different representation.
// Missing/reset history cannot establish a full native state and is refused.
func NativeRawRecord(ctx context.Context, client *gramps.Client, kind resource.Type, current resource.Object) (resource.Object, error) {
	handle := current.Str("handle")
	response, err := objectHistory(ctx, client, kind, handle, url.Values{"sort": {"-id"}, "page": {"1"}, "pagesize": {"1"}, "new": {"true"}})
	if err != nil {
		return nil, err
	}
	var changes []resource.Object
	if jsoninput.DecodeStrict(response.Body, &changes) != nil || len(changes) != 1 {
		return nil, fmt.Errorf("complete native history state unavailable for %s/%s; compare a fresh desktop snapshot before synchronization", kind.Name, handle)
	}
	state := changes[0].Obj("new_data")
	if state == nil || state.Str("_class") != resource.Class(kind) || state.Str("handle") != handle || state.Str("change") != current.Str("change") {
		return nil, errors.New("latest native history state differs from the current record; repeat synchronization review")
	}
	return state, nil
}
