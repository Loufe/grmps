package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// Scope narrows what one run may do. The zero value is the terminal: everything.
type Scope struct {
	// Commands are the top-level commands that exist; nil means all. Help and
	// the help topics always exist.
	Commands []string
	// Writes is AllWrites, NoWrites or OrdinaryWrites.
	Writes WriteScope
	// Remote means the caller is not at this machine: it names no local file,
	// keeps the environment's server and account, and gets help without the
	// global flags and usage with each usage error.
	Remote bool
}

// WriteScope is how far a run may change the tree.
type WriteScope int

const (
	// AllWrites allows every write.
	AllWrites WriteScope = iota
	// NoWrites opens no write runtime.
	NoWrites
	// OrdinaryWrites refuses writes that need a reviewed --expect hash.
	OrdinaryWrites
)

// fixedTree reports whether the command tree is narrowed, so Cobra's hidden
// completion entry points, which it adds only while executing and which can
// list local directories, must stay unreachable.
func (s Scope) fixedTree() bool { return s.Commands != nil || s.Remote }

// localAnnotation marks a flag a remote run cannot set: one that names a local
// path, session or server, or sets a write limit. A value of - lets a path
// flag name standard output instead.
const localAnnotation = "grmps-local"

// localFlag marks a declared flag for checkRemote; stdout lets - through.
func localFlag(flags *pflag.FlagSet, name string, stdout bool) {
	values := []string{}
	if stdout {
		values = []string{"-"}
	}
	if err := flags.SetAnnotation(name, localAnnotation, values); err != nil {
		panic(err)
	}
}

// pathArgumentAnnotation marks a command whose positional argument is a local path.
const pathArgumentAnnotation = "grmps-path-argument"

// pathArgument completes the positional argument at position with complete
// and marks cmd as naming a local path, so a remote run does not have it.
func pathArgument(cmd *cobra.Command, position int, complete cobra.CompletionFunc) *cobra.Command {
	cmd.ValidArgsFunction = completeArg(position, complete)
	if cmd.Annotations == nil {
		cmd.Annotations = map[string]string{}
	}
	cmd.Annotations[pathArgumentAnnotation] = "true"
	return cmd
}

// restrict removes the top-level commands scope does not list, and under
// Remote every command that cannot run without a local path and every group
// left empty. Help and the help topics, which run nothing, stay.
func restrict(root *cobra.Command, scope Scope) {
	if scope.Commands != nil {
		// Cobra would otherwise add its own completion command while executing.
		root.CompletionOptions.DisableDefaultCmd = true
		for _, cmd := range root.Commands() {
			topic := !cmd.Runnable() && !cmd.HasSubCommands()
			if !topic && cmd.Name() != "help" && !slices.Contains(scope.Commands, cmd.Name()) {
				root.RemoveCommand(cmd)
			}
		}
	}
	if scope.Remote {
		removePathCommands(root)
	}
}

func removePathCommands(group *cobra.Command) {
	for _, cmd := range group.Commands() {
		if cmd.Annotations[pathArgumentAnnotation] == "true" || requiresLocalFlag(cmd) {
			group.RemoveCommand(cmd)
		} else if cmd.HasSubCommands() {
			removePathCommands(cmd)
			if !cmd.HasSubCommands() && !cmd.Runnable() {
				group.RemoveCommand(cmd)
			}
		}
	}
}

// requiresLocalFlag reports whether cmd requires a flag checkRemote refuses.
func requiresLocalFlag(cmd *cobra.Command) bool {
	required := false
	cmd.Flags().VisitAll(func(flag *pflag.Flag) {
		stdout, local := flag.Annotations[localAnnotation]
		required = required || local && len(stdout) == 0 && len(flag.Annotations[cobra.BashCompOneRequiredFlag]) > 0
	})
	return required
}

// remoteRun marks a remote run's context for the @FILE readers.
type remoteRun struct{}

// checkLocalFile refuses an @FILE input in a remote run.
func checkLocalFile(ctx context.Context) error {
	if remote, _ := ctx.Value(remoteRun{}).(bool); remote {
		return fault.InvalidInput(errors.New("@FILE names a local file, which this caller cannot read; give the value inline or as @- on standard input"))
	}
	return nil
}

// checkRemote refuses, before any command runs, the flags a remote caller
// cannot set: a local path other than - for standard output, the session file,
// the server, the account and the write limits.
func (a *app) checkRemote(cmd *cobra.Command) error {
	if !a.env.Scope.Remote {
		return nil
	}
	refused := []string{}
	cmd.Flags().Visit(func(flag *pflag.Flag) {
		stdout, local := flag.Annotations[localAnnotation]
		if local && (len(stdout) == 0 || flag.Value.String() != "-") {
			refused = append(refused, "--"+flag.Name)
		}
	})
	if len(refused) > 0 {
		return fault.InvalidInput(fmt.Errorf("%s cannot be set here: this caller has no local files, and its server, account and write limits are fixed", strings.Join(refused, ", ")))
	}
	cmd.SetContext(context.WithValue(cmd.Context(), remoteRun{}, true))
	return nil
}

// withUsage follows a remote run's command line error with the failing
// command's usage, so the caller can correct the command without asking for
// help. Refusals and failures inside a run carry no usage.
func withUsage(err error, cmd *cobra.Command, scope Scope) error {
	var shape commandLineError
	if !scope.Remote || cmd == nil || !errors.As(err, &shape) {
		return err
	}
	return fmt.Errorf("%w\n\n%s", err, strings.TrimSpace(cmd.UsageString()))
}
