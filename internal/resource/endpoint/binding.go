package endpoint

import (
	"context"
	"fmt"

	"github.com/Loufe/grmps/internal/gramps"
)

// Binding identifies the active server and tree without changing either.
func Binding(ctx context.Context, client *gramps.Client) (string, string, error) {
	server, tree, _, err := AccountBinding(ctx, client)
	return server, tree, err
}

// AccountBinding is Binding with the account's user name, which may be empty,
// from the same account read.
func AccountBinding(ctx context.Context, client *gramps.Client) (string, string, string, error) {
	server := client.BaseURL()
	user, err := CurrentUser(ctx, client)
	if err != nil {
		return "", "", "", err
	}
	tree := user.Str("tree")
	if tree == "" {
		// Single-tree deployments can leave the user assignment empty. The
		// authenticated metadata still identifies the actual active database.
		metadata, err := ServerMetadata(ctx, client)
		if err != nil {
			return "", "", "", err
		}
		tree = metadata.Obj("database").Str("id")
		if tree == "" {
			return "", "", "", fmt.Errorf("server omitted active database identity; cannot bind a reconciliation plan")
		}
	}
	return server, tree, user.Str("name"), nil
}
