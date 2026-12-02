package cli

import (
	"context"
	"net/url"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/native"
	"github.com/spf13/cobra"
)

const historyListExample = "  grmps history list --limit 10\n  grmps history list --after-id 1234"

const historyGetExample = "  grmps history get 1234"

const historyObjectExample = "  grmps history object person:I0001"

const historyUndoHelp = "Preview with --dry-run to see the change and the server's check for later edits to the same records. The server runs the undo as a job and refuses it if a record changed since, unless --force. If the job is not followed to the end, observe it with server-job wait."

const historyUndoExample = "  grmps history undo 1234 --dry-run\n  grmps history undo 1234"

func (a *app) historyCommand() *cobra.Command {
	root := &cobra.Command{
		Use:   "history",
		Short: "Show the tree's change history and undo a change",
	}
	var paging pageFlags
	var beforeID, afterID string
	list := &cobra.Command{
		Use:     "list",
		Short:   "List recent changes, newest first",
		Example: historyListExample,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			q := url.Values{"sort": {"-id"}}
			for key, value := range map[string]string{"before_id": beforeID, "after_id": afterID} {
				if value != "" {
					if err := endpoint.ValidateTransactionID(value); err != nil {
						return err
					}
					q.Set(key, value)
				}
			}
			read := collectionOptions{paging: paging.Paging, transform: resource.RecordChanges}
			if a.raw {
				q.Set("old", "true")
				q.Set("new", "true")
				read.transform = nil
			}
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				page, err := readCollection(ctx, client, "transactions/history/", q, read)
				return endpoint.HistoryPage{Page: page}, err
			})
		},
	}
	paging.attach(list, "transactions", true)
	list.Flags().StringVar(&beforeID, "before-id", "", "Read IDs strictly below this exact ID")
	list.Flags().StringVar(&afterID, "after-id", "", "Read IDs strictly above this exact ID")
	get := &cobra.Command{
		Use:     "get ID",
		Short:   "Show one change with the records before and after",
		Example: historyGetExample,
		Args:    cobra.ExactArgs(1),
		RunE:    a.historyGet,
	}
	object := &cobra.Command{
		Use:     "object TYPE:ID",
		Short:   "Show a record's change history",
		Example: historyObjectExample,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if _, _, err := resource.ParseTarget(args[0]); err != nil {
				return fault.InvalidInput(err)
			}
			client, err := a.client(cmd.Context(), true)
			if err != nil {
				return err
			}
			resp, err := endpoint.ObjectHistory(cmd.Context(), client, args[0])
			if err != nil {
				return err
			}
			return a.outputValue(cmd, output.NativeDocument{Data: resp.Body, View: endpoint.ObjectHistoryView{Body: resp.Body}})
		},
	}
	var options native.UndoOptions
	undo := &cobra.Command{
		Annotations: map[string]string{"write": "true"},
		Use:         "undo ID",
		Short:       "Undo one recorded change",
		Long:        historyUndoHelp,
		Example:     historyUndoExample,
		Args:        cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			options.ID, options.Stored = args[0], a.raw
			if err := options.Validate(); err != nil {
				return err
			}
			return a.runWrite(cmd, func(ctx context.Context, runtime write.Runtime) (write.Result, error) {
				return native.Undo(ctx, runtime, options)
			})
		},
	}
	attachReviewFlags(undo, previewOnly, &options.DryRun, nil, "Preview the change and any conflicts without undoing")
	undo.Flags().BoolVar(&options.Force, "force", false, "Undo even when later edits changed the same records, overwriting them")
	jobFlags(undo, &options.Job, phasedJobHelp(true))
	root.AddCommand(list, get, object, undo)
	return root
}

func (a *app) historyGet(cmd *cobra.Command, args []string) error {
	if err := endpoint.ValidateTransactionID(args[0]); err != nil {
		return err
	}
	path, query := "transactions/history/"+args[0], url.Values{"old": {"true"}, "new": {"true"}}
	if a.raw {
		return a.get(cmd, path, query)
	}
	return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
		transaction, err := resource.ReadJSON[resource.Object](ctx, client, path, query, "invalid history transaction")
		if err != nil {
			return nil, err
		}
		return endpoint.Transaction{Object: resource.RecordChanges(transaction)}, nil
	})
}
