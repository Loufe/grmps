package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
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
	// Remote means the caller is not at this machine: it keeps the
	// environment's server and account, names local paths only inside Folder,
	// and gets help without the global flags and usage with each usage error.
	Remote bool
	// Folder is the one directory whose files a remote caller may name, as an
	// absolute path with its links resolved. Without it the caller names none.
	Folder string
	// browserSetup is available through the bundled plugin's setup tool.
	browserSetup bool
	// folderErr explains why a saved folder could not be used on this call.
	folderErr error
	// review is the preview or approval supplied by the MCP tool envelope.
	review *toolReview
}

// WriteScope is how far a run may change the tree.
type WriteScope int

const (
	// AllWrites allows every write.
	AllWrites WriteScope = iota
	// NoWrites opens no write runtime, and a remote run under it saves no file.
	NoWrites
	// OrdinaryWrites refuses writes that need a reviewed --expect hash.
	OrdinaryWrites
)

// fixedTree reports whether the command tree is narrowed, so Cobra's hidden
// completion entry points, which it adds only while executing and which can
// list local directories, must stay unreachable.
func (s Scope) fixedTree() bool { return s.Commands != nil || s.Remote }

// fixedAnnotation marks a flag a remote run cannot set: the session, server
// or account, a write limit, or an option that removes local files.
const fixedAnnotation = "grmps-fixed"

// fixedFlag marks a declared flag as one a remote run cannot set.
func fixedFlag(flags *pflag.FlagSet, name string) {
	annotate(flags, name, fixedAnnotation, "true")
}

// pathAnnotation marks a flag that names a local path; its value is how the
// command uses the path.
const pathAnnotation = "grmps-path"

// How a command uses a path it is given.
const (
	// pathRead is a file or directory the command only reads.
	pathRead = "read"
	// pathSave is a file or directory the command creates or changes.
	pathSave = "save"
	// pathOutput is pathSave where - names standard output instead.
	pathOutput = "output"
)

func annotate(flags *pflag.FlagSet, name, key, value string) {
	if err := flags.SetAnnotation(name, key, []string{value}); err != nil {
		panic(err)
	}
}

// pathArgumentAnnotation marks a command whose positional argument is a local
// path; its value is the argument's position. savedArgumentAnnotation marks
// that path as one the command creates or changes.
const (
	pathArgumentAnnotation  = "grmps-path-argument"
	savedArgumentAnnotation = "grmps-saved-argument"
)

// pathArgument completes the positional argument at position with complete
// and marks it as a local path cmd reads, which a remote run names only
// inside its folder. checkRemote confines only one path argument, so a second
// panics rather than going unconfined.
func pathArgument(cmd *cobra.Command, position int, complete cobra.CompletionFunc) *cobra.Command {
	if _, marked := cmd.Annotations[pathArgumentAnnotation]; marked {
		panic(fmt.Sprintf("%s has a path argument already", cmd.Name()))
	}
	cmd.ValidArgsFunction = completeArg(position, complete)
	if cmd.Annotations == nil {
		cmd.Annotations = map[string]string{}
	}
	cmd.Annotations[pathArgumentAnnotation] = strconv.Itoa(position)
	return cmd
}

// savedArgument is a first pathArgument that cmd creates or changes.
func savedArgument(cmd *cobra.Command, complete cobra.CompletionFunc) *cobra.Command {
	pathArgument(cmd, 0, complete).Annotations[savedArgumentAnnotation] = "true"
	return cmd
}

// terminalAnnotation marks a command no remote run has.
const terminalAnnotation = "grmps-terminal"

// missingFolderAnnotation keeps a disabled command recognizable by name while
// leaving it out of the command list.
const missingFolderAnnotation = "grmps-missing-folder"

// terminalOnly keeps cmd from every remote run.
func terminalOnly(cmd *cobra.Command) *cobra.Command {
	if cmd.Annotations == nil {
		cmd.Annotations = map[string]string{}
	}
	cmd.Annotations[terminalAnnotation] = "true"
	return cmd
}

// restrict removes the top-level commands scope does not list, and under
// Remote every command a remote run cannot use and every group left empty.
// Help and the help topics, which run nothing, stay.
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
		restrictRemote(root, scope)
	}
}

// restrictRemote removes commands whose permissions cannot be granted here and
// marks commands that can run after the user configures a folder.
func restrictRemote(group *cobra.Command, scope Scope) {
	for _, cmd := range group.Commands() {
		_, path := cmd.Annotations[pathArgumentAnnotation]
		if cmd.Annotations[terminalAnnotation] == "true" || requiresFlag(cmd, fixedAnnotation) {
			group.RemoveCommand(cmd)
			continue
		}
		hadChildren := cmd.HasSubCommands()
		restrictRemote(cmd, scope)
		switch {
		case hadChildren && !cmd.HasSubCommands() && !cmd.Runnable():
			group.RemoveCommand(cmd)
		case scope.Folder == "" && (path || requiresFlag(cmd, pathAnnotation) || hadChildren && !cmd.Runnable() && !cmd.HasAvailableSubCommands()):
			cmd.Hidden = true
			if cmd.Annotations == nil {
				cmd.Annotations = map[string]string{}
			}
			cmd.Annotations[missingFolderAnnotation] = scope.folderRefusal()
		}
	}
}

func (s Scope) folderAdvice() string {
	if s.browserSetup {
		return "open Gramps Web → Set up in Codex, or request the browser link with gramps_setup, and fill in Folder for files"
	}
	return "set Folder for files in the Gramps extension settings, or set GRAMPS_FOLDER in the MCP server configuration, then reconnect"
}

func (s Scope) folderRefusal() string {
	if s.folderErr != nil {
		return fmt.Sprintf("the saved folder is unavailable (%v). To restore file access, %s", s.folderErr, s.folderAdvice())
	}
	return "no folder is configured. To enable file access, " + s.folderAdvice()
}

// requiresFlag reports whether cmd requires a flag marked with annotation
// that has no other value to take, as an output has in standard output.
func requiresFlag(cmd *cobra.Command, annotation string) bool {
	required := false
	cmd.Flags().VisitAll(func(flag *pflag.Flag) {
		use, marked := flag.Annotations[annotation]
		required = required || marked && !slices.Contains(use, pathOutput) && len(flag.Annotations[cobra.BashCompOneRequiredFlag]) > 0
	})
	return required
}

// runScope carries the run's scope to the @FILE readers. Run sets it before
// Cobra parses anything, so every hook, validator and handler sees it.
type runScope struct{}

// localFile returns the path an @FILE input names: unchanged at a terminal
// and inside the folder in a remote run. A context that carries no scope
// reads nothing, so a reader Run did not start cannot escape the folder.
func localFile(ctx context.Context, path string) (string, error) {
	scope, known := ctx.Value(runScope{}).(Scope)
	if !known {
		return "", errors.New("@FILE read outside a command run, which sets the folder it may name")
	}
	if !scope.Remote {
		return path, nil
	}
	return scope.inFolder("@FILE", path, "; give the value inline or as @- on standard input")
}

// checkRemote settles, before any command runs, what a remote caller named.
// It refuses the fixed flags, and puts each local path inside the folder or
// refuses it: a path flag other than - for standard output, and the path
// argument. A run that only reads saves no file.
func (a *app) checkRemote(cmd *cobra.Command, args []string) error {
	scope := a.env.Scope
	if !scope.Remote {
		return nil
	}
	var fixed []string
	var failure error
	place := func(name, use, path string, set func(string) error) {
		if failure != nil {
			return
		}
		if use != pathRead && scope.Writes == NoWrites {
			failure = fault.InvalidInput(fmt.Errorf("%s saves a local file, and this run only reads", name))
			return
		}
		placed, err := scope.inFolder(name, path, "")
		if err == nil && use != pathRead && placed == scope.Folder {
			// A file saved under the folder's own name would be written
			// beside it, as media replace --backup writes FILE.json.
			err = fault.InvalidInput(fmt.Errorf("%s names the folder set for grmps itself; name a new file or folder inside it", name))
		}
		if err == nil {
			err = set(placed)
		}
		failure = err
	}
	cmd.Flags().Visit(func(flag *pflag.Flag) {
		if _, marked := flag.Annotations[fixedAnnotation]; marked {
			fixed = append(fixed, "--"+flag.Name)
		}
		if use := flag.Annotations[pathAnnotation]; len(use) == 1 && (use[0] != pathOutput || flag.Value.String() != "-") {
			place("--"+flag.Name, use[0], flag.Value.String(), flag.Value.Set)
		}
	})
	if len(fixed) > 0 {
		return fault.InvalidInput(fmt.Errorf("%s cannot be set here: this caller keeps the server, account and write limits it was given and removes no local files", strings.Join(fixed, ", ")))
	}
	// Cobra passes the run function this same slice, so the command reads the
	// placed path.
	if position, err := strconv.Atoi(cmd.Annotations[pathArgumentAnnotation]); err == nil && position < len(args) {
		use := pathRead
		if cmd.Annotations[savedArgumentAnnotation] == "true" {
			use = pathSave
		}
		place("the path "+strconv.Quote(args[position]), use, args[position], func(placed string) error {
			args[position] = placed
			return nil
		})
	}
	if failure != nil {
		return failure
	}
	return scope.applyToolReview(cmd)
}

// inFolder returns path, which name gave, as an absolute path inside the
// folder: a relative path starts there, and one that leaves the folder,
// directly or through a link, is refused, as is an empty path. Without a
// folder every path is refused, with advice on what the caller can do
// instead. The check precedes the use, which is enough against a caller that
// reaches files only through these commands, none of which creates a link. A
// directory junction the user placed in the folder is followed, as Go does
// not report it as a link.
func (s Scope) inFolder(name, path, advice string) (string, error) {
	if path == "" {
		return "", fault.InvalidInput(fmt.Errorf("%s names no path", name))
	}
	if s.Folder == "" {
		return "", fault.InvalidInput(fmt.Errorf("%s names a local file, but %s%s", name, s.folderRefusal(), advice))
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(s.Folder, path)
	}
	outside := fault.InvalidInput(fmt.Errorf("%s must be inside the folder set for grmps, %s; a relative path starts there", name, s.Folder))
	// The path as written is checked first, so nothing outside the folder is
	// looked up, such as a network share that a Windows path names.
	if !within(s.Folder, path) {
		return "", outside
	}
	placed, err := resolveExisting(path)
	if err != nil {
		return "", fmt.Errorf("check %s: %w", name, err)
	}
	if !within(s.Folder, placed) {
		return "", outside
	}
	return placed, nil
}

// resolveExisting returns path with the links in its existing part resolved;
// what does not exist yet is new and leads nowhere else.
func resolveExisting(path string) (string, error) {
	existing, added := filepath.Clean(path), ""
	for {
		if _, err := os.Lstat(existing); err == nil {
			break
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			return "", fmt.Errorf("%s does not exist", existing)
		}
		existing, added = parent, filepath.Join(filepath.Base(existing), added)
	}
	resolved, err := filepath.EvalSymlinks(existing)
	if err != nil {
		return "", err
	}
	return filepath.Join(resolved, added), nil
}

// within reports whether path is directory or lies under it.
func within(directory, path string) bool {
	relative, err := filepath.Rel(directory, path)
	return err == nil && filepath.IsLocal(relative)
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
