package cli

import (
	"errors"

	"github.com/Loufe/grmps/internal/connect"
	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/write"
	"github.com/spf13/cobra"
)

// writeRuntime uses the command's default connection timeout.
func (a *app) writeRuntime(cmd *cobra.Command) (write.Runtime, error) {
	return a.runtime(cmd, a.connection(a.timeout))
}

// runtime checks the command's scope and confirmation before opening a write runtime.
func (a *app) runtime(cmd *cobra.Command, options connect.Options) (write.Runtime, error) {
	if a.env.Scope.Writes == NoWrites {
		return write.Runtime{}, fault.InvalidInput(errors.New(cmd.CommandPath() + " can change the tree, and this run only reads; nothing was sent"))
	}
	if err := checkConfirmation(cmd, a.env.Scope.Writes); err != nil {
		return write.Runtime{}, err
	}
	options.Operation = cmd.CommandPath()
	return connect.Runtime(cmd.Context(), options)
}
