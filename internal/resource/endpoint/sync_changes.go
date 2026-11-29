package endpoint

import (
	"context"
	"errors"
	"math/big"
	"net/url"
	"strconv"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

// SyncChangeList lists the native transactions after after_id through
// through_id for the active server, tree and account. A complete interval
// names the baseline to record once it is applied; a bounded one names the
// cursor to read on from.
type SyncChangeList struct {
	resource.Listing[resource.Object]
	AfterID           string `json:"after_id"`
	ThroughID         string `json:"through_id"`
	BaselineCandidate string `json:"baseline_candidate,omitempty"`
	NextAfterID       string `json:"next_after_id,omitempty"`
	Server            string `json:"server"`
	Tree              string `json:"tree"`
	User              string `json:"user"`
}

// SyncChanges captures an exact, stable native transaction interval, in the
// pages paging's stop rule selects. A bounded read has a resumable cursor but
// cannot advance the synchronization baseline.
func SyncChanges(ctx context.Context, client *gramps.Client, after string, paging resource.Paging) (SyncChangeList, error) {
	lower, ok := new(big.Int).SetString(after, 10)
	if !ok || lower.Sign() < 0 {
		return SyncChangeList{}, fault.InvalidInput(errors.New("sync changes requires a nonnegative exact --after-id"))
	}
	identity, err := AdminIdentity(ctx, client)
	if err != nil {
		return SyncChangeList{}, err
	}
	// Every history read needs ViewPrivate; the server's 403 reports a token without it.
	if lower.Sign() != 0 {
		if _, err := client.Get(ctx, "transactions/history/"+lower.String(), nil); err != nil {
			if resource.IsNotFound(err) {
				return SyncChangeList{}, errors.New("transaction baseline is unavailable; history may have been reset or pruned, so compare a fresh full native snapshot")
			}
			return SyncChangeList{}, err
		}
	}
	boundary, err := resource.TransactionBoundary(ctx, client)
	if err != nil {
		return SyncChangeList{}, err
	}
	upper, ok := new(big.Int).SetString(boundary, 10)
	if !ok || lower.Cmp(upper) > 0 {
		return SyncChangeList{}, errors.New("synchronization cursor exceeds the current native transaction boundary")
	}
	through := new(big.Int).Add(upper, big.NewInt(1)).String()
	cursor := new(big.Int).Set(lower)
	records := []resource.Object{}
	complete := cursor.Cmp(upper) == 0
	for pages := 0; !complete && (pages == 0 || paging.More(len(records))); pages++ {
		pageSize := paging.Size
		if paging.Limit > 0 {
			pageSize = min(pageSize, paging.Limit-len(records))
		}
		response, err := client.Get(ctx, "transactions/history/", url.Values{"sort": {"id"}, "after_id": {cursor.String()}, "before_id": {through}, "page": {"1"}, "pagesize": {strconv.Itoa(pageSize)}, "old": {"true"}, "new": {"true"}})
		if err != nil {
			return SyncChangeList{}, err
		}
		var page []resource.Object
		if jsoninput.DecodeStrict(response.Body, &page) != nil || page == nil || len(page) > pageSize {
			return SyncChangeList{}, errors.New("invalid native synchronization history page")
		}
		if len(page) == 0 {
			return SyncChangeList{}, errors.New("native history interval ended before its transaction boundary; download a fresh full native snapshot")
		}
		for _, record := range page {
			id, ok := new(big.Int).SetString(record.Str("id"), 10)
			if !ok || id.Cmp(cursor) <= 0 || id.Cmp(upper) > 0 {
				return SyncChangeList{}, errors.New("native synchronization history IDs are repeated, unordered or outside the reviewed interval")
			}
			if _, found, err := record.ObjectsField("changes"); err != nil {
				return SyncChangeList{}, err
			} else if !found {
				return SyncChangeList{}, errors.New("native synchronization transaction omitted changes")
			}
			cursor.Set(id)
			records = append(records, record)
		}
		complete = cursor.Cmp(upper) == 0
	}
	fresh, err := resource.TransactionBoundary(ctx, client)
	if err != nil {
		return SyncChangeList{}, err
	}
	if fresh != boundary {
		return SyncChangeList{}, fault.Conflict(errors.New("native transaction history changed during synchronization inspection; repeat the read"))
	}
	result := SyncChangeList{AfterID: lower.String(), ThroughID: boundary, Server: identity.Server, Tree: identity.Tree, User: identity.UserName()}
	if complete {
		result.Listing, result.BaselineCandidate = resource.CompleteListing(records), boundary
	} else {
		result.Listing, result.NextAfterID = resource.ListingOf(records, nil, false), cursor.String()
	}
	return result, nil
}
