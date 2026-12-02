package cli

import (
	"context"
	"errors"
	"io"
	"strconv"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/settings"
	"github.com/spf13/cobra"
)

const syncTokenListExample = "  grmps auth sync-token list"

func (a *app) syncTokenCommand() *cobra.Command {
	group := &cobra.Command{
		Use:   "sync-token",
		Short: "Manage this account's labeled device sync tokens",
	}
	group.AddCommand(&cobra.Command{
		Use:     "list",
		Short:   "List sync device IDs, labels and usage without secrets",
		Args:    cobra.NoArgs,
		Example: syncTokenListExample,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				tokens, err := endpoint.SyncTokens(ctx, client)
				if err != nil {
					return nil, err
				}
				return syncTokenList{Scope: "sync", Tokens: tokens, Count: len(tokens)}, nil
			})
		},
	})
	group.AddCommand(a.syncTokenMutationCommand("create"), a.syncTokenMutationCommand("revoke"))
	return group
}

// syncTokenList is this account's sync device tokens, without their secrets.
type syncTokenList struct {
	Scope  string                   `json:"scope"`
	Tokens []endpoint.SyncTokenInfo `json:"tokens"`
	Count  int                      `json:"count"`
}

const syncTokenMutationHelp = "Preview with --dry-run, then confirm with --expect REVIEW_HASH. Sync tokens are separate from calendar feed tokens and from this login session."

const syncTokenCreateExample = "  grmps auth sync-token create --label laptop --output laptop.json --dry-run\n  grmps auth sync-token create --label laptop --output laptop.json --expect REVIEW_HASH"

const syncTokenCreateHelp = syncTokenMutationHelp + " The token is shown only once, so it is saved to a new private --output file."

const syncTokenRevokeHelp = syncTokenMutationHelp + " Only the selected device's token is revoked."

const syncTokenRevokeExample = "  grmps auth sync-token revoke 12 --dry-run\n  grmps auth sync-token revoke 12 --expect REVIEW_HASH"

func (a *app) syncTokenMutationCommand(action string) *cobra.Command {
	opts := settings.SyncTokenOptions{Action: action}
	cmd := &cobra.Command{
		Use:         action,
		Short:       "Create a labeled sync token in a private file",
		Args:        cobra.NoArgs,
		Annotations: map[string]string{"write": "true"},
		Long:        syncTokenCreateHelp,
		Example:     syncTokenCreateExample,
	}
	if action == "create" {
		cmd.Flags().StringVar(&opts.Label, "label", "", "Unique device label (1–100 characters)")
		savedFileFlag(cmd, &opts.Output, "output", "New private sync credential JSON file; stdout is refused")
		requireFlags(cmd, "label")
		requireFlags(cmd, "output")
	} else {
		cmd.Long = syncTokenRevokeHelp
		cmd.Use, cmd.Short, cmd.Args = "revoke TOKEN_ID", "Revoke one device's sync token", cobra.ExactArgs(1)
		cmd.Example = syncTokenRevokeExample
	}
	attachReviewFlags(cmd, expectRequired, &opts.DryRun, &opts.Expect, "Preview the device, account and tree without writing")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if action == "revoke" {
			id, err := strconv.ParseInt(args[0], 10, 64)
			if err != nil || id <= 0 {
				return fault.InvalidInput(errors.New("TOKEN_ID must be a positive integer from auth sync-token list"))
			}
			opts.ID = id
		}
		if err := opts.Validate(); err != nil {
			return err
		}
		return a.runWrite(cmd, func(ctx context.Context, runtime write.Runtime) (write.Result, error) {
			return settings.SyncToken(ctx, runtime, opts)
		})
	}
	return cmd
}

func (r syncTokenList) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Fields(output.Field("Scope", r.Scope))
	p.Document(endpoint.SyncTokenList(r.Tokens))
	return p.Err()
}
