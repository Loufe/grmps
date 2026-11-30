package endpoint

import (
	"context"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
)

// SyncState identifies the active server, tree and account, with the tree's
// native fingerprint, the server's metadata and whether the token may apply
// synchronized changes.
type SyncState struct {
	Server   string                   `json:"server"`
	Tree     string                   `json:"tree"`
	User     string                   `json:"user"`
	Snapshot resource.TreeFingerprint `json:"snapshot"`
	Metadata resource.Object          `json:"metadata"`
	CanApply bool                     `json:"can_apply"`
}

// SyncStatus reports the exact active tree, its full native record fingerprint
// and transaction metadata for desktop synchronization. The snapshot starts
// from the transaction history, which the server refuses with 403 without
// ViewPrivate, so it never fingerprints a private-filtered tree.
func SyncStatus(ctx context.Context, client *gramps.Client) (SyncState, error) {
	identity, err := AdminIdentity(ctx, client)
	if err != nil {
		return SyncState{}, err
	}
	fingerprint, err := resource.FingerprintTree(ctx, client)
	if err != nil {
		return SyncState{}, err
	}
	metadata, err := ServerMetadata(ctx, client)
	if err != nil {
		return SyncState{}, err
	}
	return SyncState{Server: identity.Server, Tree: identity.Tree, User: identity.UserName(), Snapshot: fingerprint, Metadata: metadata, CanApply: identity.Has(OperationPermissions["native_sync"]...)}, nil
}
