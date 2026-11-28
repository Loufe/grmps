package cli

import (
	"errors"

	"github.com/Loufe/grmps/internal/connect"
	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/write"
	"github.com/spf13/cobra"
)

// writeRuntime checks a required --expect confirmation and opens the
// authenticated write runtime.
func (a *app) writeRuntime(cmd *cobra.Command) (write.Runtime, error) {
	if err := checkConfirmation(cmd, a.env.Scope.Writes); err != nil {
		return write.Runtime{}, err
	}
	return a.runtime(cmd, a.connection(a.timeout))
}

// runtime opens the write runtime for options, owned by cmd. It does not
// check a required --expect confirmation, so only commands without one use it
// directly. It is the only way to a write runtime, so a run under NoWrites
// refuses here and cannot send a change.
func (a *app) runtime(cmd *cobra.Command, options connect.Options) (write.Runtime, error) {
	if a.env.Scope.Writes == NoWrites {
		return write.Runtime{}, fault.InvalidInput(errors.New(cmd.CommandPath() + " can change the tree, and this run only reads; nothing was sent"))
	}
	options.Operation = cmd.CommandPath()
	return connect.Runtime(cmd.Context(), options)
}
