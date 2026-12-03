package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Loufe/grmps/internal/connect"
	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/mcpserver"
	"github.com/spf13/cobra"
)

// mcpCommands are the top-level commands an assistant may reach, besides help
// and the help topics. A new command stays out until it is added here.
var mcpCommands = []string{
	"status", "search", "people", "families", "events", "places", "citations", "sources", "repositories", "media", "notes", "tags",
	"tasks", "history", "audit", "dna", "maps", "names", "types", "filters", "bookmarks", "statistics", "schema", "query-schema",
	"capabilities", "backup", "collection", "import", "reconcile", "export", "report",
}

const mcpHelp = "Serves the tree to an AI assistant, such as Claude Desktop, over the Model Context Protocol on standard input and output. The app's server entry holds its configuration, as below: GRAMPS_URL, GRAMPS_USERNAME and GRAMPS_PASSWORD sign in without auth login, GRAMPS_FOLDER names the one folder whose files a tool call may read and save, and a write may change " + toolRecordChanges + " records unless GRAMPS_MAX_RECORD_CHANGES sets another limit. Each tool call runs one command in this process, so mcp takes no global flags; grmps help assistant is the orientation it sends."

const mcpExample = `  grmps mcp
  {"mcpServers": {"gramps": {"command": "grmps", "args": ["mcp"], "env": {"GRAMPS_URL": "https://gramps.example.com", "GRAMPS_USERNAME": "assistant", "GRAMPS_PASSWORD": "PASSWORD"}}}}`

func (a *app) mcpCommand() *cobra.Command {
	var browserSetup bool
	command := &cobra.Command{
		Use:     "mcp",
		Short:   "Serve the tree to an AI assistant over the Model Context Protocol",
		Long:    mcpHelp,
		Example: mcpExample,
		Args:    cobra.NoArgs,
		// Each tool call is a separate run that would not see global flags.
		Annotations: map[string]string{noGlobalFlagsAnnotation: "set the environment its tool calls read, such as GRAMPS_URL"},
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.serveMCP(cmd, browserSetup)
		},
	}
	command.Flags().BoolVar(&browserSetup, "browser-setup", false, "Offer browser sign-in and file access setup for the named GRAMPS_ACCOUNT")
	return command
}

func (a *app) serveMCP(cmd *cobra.Command, browser bool) error {
	ctx, cancel := context.WithCancel(cmd.Context())
	defer cancel()
	options := mcpserver.Options{Version: a.version, Instructions: assistantTopic, ShowEvidence: showEvidence(cmd.Root()), Log: cmd.ErrOrStderr()}
	folder, err := a.mcpFolder(ctx, browser, &options)
	if err != nil {
		return err
	}
	options.Run = func(ctx context.Context, invocation mcpserver.Invocation) (out mcpserver.Output) {
		path, folderErr := folder(ctx)
		env := toolEnvironment(a.env, invocation.Class, path)
		if invocation.Preview || invocation.Class == mcpserver.Reviewed {
			env.Scope.review = &toolReview{preview: invocation.Preview, expect: invocation.Expect}
		}
		env.Scope.browserSetup = browser
		env.Scope.folderErr = folderErr
		err := Run(ctx, a.version, invocation.Args, Streams{In: strings.NewReader(invocation.Input), Out: &out.Stdout, Err: &out.Stderr}, env)
		out.Exit = ExitCode(err)
		return out
	}
	return mcpserver.Serve(ctx, cmd.InOrStdin(), cmd.OutOrStdout(), options)
}

func (a *app) mcpFolder(ctx context.Context, browser bool, options *mcpserver.Options) (func(context.Context) (string, error), error) {
	if browser {
		setup, err := a.mcpBrowserSetup()
		if err != nil {
			return nil, err
		}
		options.Setup = func() (string, error) { return setup.open(ctx) }
		return setup.currentFolder, nil
	}
	named := a.getenv("GRAMPS_FOLDER")
	if strings.HasPrefix(named, "${") {
		named = ""
	}
	folder, err := checkToolFolder(a.connection(a.timeout), named, "GRAMPS_FOLDER")
	return func(context.Context) (string, error) { return folder, nil }, err
}

// toolWrites is how far each tool class may change the tree; an unknown
// class only reads.
func toolWrites(class mcpserver.Class) WriteScope {
	switch class {
	case mcpserver.Write:
		return OrdinaryWrites
	case mcpserver.Reviewed:
		return AllWrites
	default:
		return NoWrites
	}
}

// toolRecordChanges bounds each write of a tool call whose environment sets
// no GRAMPS_MAX_RECORD_CHANGES, since a server entry is often only a server
// and a login.
const toolRecordChanges = "25"

// checkToolFolder resolves the user's chosen path and keeps it apart from
// the session files, so no tool call can read a token or replace a login.
func checkToolFolder(options connect.Options, named, label string) (string, error) {
	if named == "" {
		return "", nil
	}
	if !filepath.IsAbs(named) {
		return "", fault.InvalidInput(fmt.Errorf("%s must be an absolute directory path", label))
	}
	folder, err := filepath.EvalSymlinks(named)
	if err == nil {
		var info os.FileInfo
		if info, err = os.Stat(folder); err == nil && !info.IsDir() {
			err = errors.New("not a directory")
		}
	}
	if err != nil {
		return "", fault.InvalidInput(fmt.Errorf("%s must be an existing directory: %w", label, err))
	}
	sessions, err := connect.SessionDirectories(options)
	if err != nil {
		return "", err
	}
	for _, directory := range sessions {
		if directory, err = resolveExisting(directory); err != nil {
			return "", err
		}
		if within(folder, directory) || within(directory, folder) {
			return "", fault.InvalidInput(fmt.Errorf("%s %s holds or lies in %s, where grmps keeps its logins; choose a folder for genealogy files only", label, folder, directory))
		}
	}
	return folder, nil
}

// showEvidence lists the top-level commands whose show subcommand takes
// --evidence, read from the command tree that declares it.
func showEvidence(root *cobra.Command) []string {
	var types []string
	for _, group := range root.Commands() {
		for _, show := range group.Commands() {
			if show.Name() == "show" && show.Flags().Lookup("evidence") != nil {
				types = append(types, group.Name())
			}
		}
	}
	return types
}

// toolEnvironment is the environment of one tool call: the reachable
// commands, local files only in folder, the writes its class allows and a
// write limit.
func toolEnvironment(env Environment, class mcpserver.Class, folder string) Environment {
	env.Scope = Scope{Commands: mcpCommands, Writes: toolWrites(class), Remote: true, Folder: folder}
	getenv := env.Getenv
	env.Getenv = func(key string) string {
		value := ""
		if getenv != nil {
			value = getenv(key)
		}
		if key == "GRAMPS_MAX_RECORD_CHANGES" && value == "" {
			return toolRecordChanges
		}
		return value
	}
	return env
}
