package resource

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"net/url"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
)

type TreeFingerprint struct {
	SHA256      string         `json:"sha256"`
	Counts      map[string]int `json:"counts"`
	Transaction string         `json:"transaction"`
}

// TransactionBoundary uses exact native transaction IDs. Unavailable history
// cannot prove freshness for a destructive native reset or synchronization.
func TransactionBoundary(ctx context.Context, client *gramps.Client) (string, error) {
	records, err := ReadJSON[[]Object](ctx, client, "transactions/history/", url.Values{"page": {"1"}, "pagesize": {"1"}, "sort": {"-id"}}, "invalid native transaction boundary")
	if err != nil {
		return "", err
	}
	if len(records) == 0 {
		return "0", nil
	}
	id := records[0].Str("id")
	if id == "" || strings.Trim(id, "0123456789") != "" {
		return "", errors.New("native transaction boundary omitted an exact numeric ID")
	}
	return id, nil
}

// BoundaryConflict reports changes committed during an inspection, between
// its transaction boundaries before and after.
func BoundaryConflict(inspection, before, after string) error {
	return fault.Conflict(fmt.Errorf("native tree changed during %s (transactions %s to %s); history list --after-id %s shows the changes; repeat inspection", inspection, before, after, before))
}

func FingerprintTree(ctx context.Context, client *gramps.Client) (TreeFingerprint, error) {
	fingerprint, _, err := snapshotTree(ctx, client, false)
	return fingerprint, err
}

// SnapshotTree returns all native records and their exact transaction boundary.
func SnapshotTree(ctx context.Context, client *gramps.Client) (TreeFingerprint, []RecordSnapshot, error) {
	return snapshotTree(ctx, client, true)
}

func snapshotTree(ctx context.Context, client *gramps.Client, retain bool) (TreeFingerprint, []RecordSnapshot, error) {
	result := TreeFingerprint{Counts: map[string]int{}}
	records := []RecordSnapshot{}
	before, err := TransactionBoundary(ctx, client)
	if err != nil {
		return result, nil, err
	}
	digest := sha256.New()
	for _, kind := range Types {
		collection, err := ReadCollection(ctx, client, kind.Name+"/", url.Values{"pagesize": {"1000"}})
		if err != nil {
			return result, nil, err
		}
		if !collection.Complete {
			return result, nil, errors.New("native record snapshot is incomplete")
		}
		slices.SortFunc(collection.Records, func(a, b Object) int { return strings.Compare(a.Str("handle"), b.Str("handle")) })
		result.Counts[kind.Name] = len(collection.Records)
		for _, record := range collection.Records {
			if err := digestRecord(digest, kind.Name, record); err != nil {
				return result, nil, err
			}
			if retain {
				records = append(records, RecordSnapshot{Type: kind, Record: record})
			}
		}
	}
	after, err := TransactionBoundary(ctx, client)
	if err != nil {
		return result, nil, err
	}
	if before != after {
		return result, nil, fault.Conflict(errors.New("native tree changed while its full record snapshot was read; retry inspection"))
	}
	result.Transaction, result.SHA256 = after, fmt.Sprintf("%x", digest.Sum(nil))
	return result, records, nil
}

func digestRecord(digest hash.Hash, kind string, record Object) error {
	body, err := Encode(Object{"type": kind, "record": map[string]any(record)})
	if err != nil {
		return err
	}
	digest.Write(body)
	digest.Write([]byte{'\n'})
	return nil
}

// FingerprintRecords digests records in SnapshotTree order, so a filtered
// subset of a later snapshot reproduces an earlier tree's SHA256 when unchanged.
func FingerprintRecords(records []RecordSnapshot) (string, error) {
	digest := sha256.New()
	for _, record := range records {
		if err := digestRecord(digest, record.Type.Name, record.Record); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("%x", digest.Sum(nil)), nil
}
