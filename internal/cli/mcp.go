package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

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
	"capabilities", "backup", "collection", "export", "report",
}

const mcpHelp = "Serves the tree to an AI assistant, such as Claude Desktop, over the Model Context Protocol on standard input and output. The app's server entry holds its configuration, as below: GRAMPS_URL, GRAMPS_USERNAME and GRAMPS_PASSWORD sign in without auth login, GRAMPS_FOLDER names the one folder whose files a tool call may read and save, and a write may change 25 records unless GRAMPS_MAX_RECORD_CHANGES sets another limit. Each tool call runs one command in this process, so mcp takes no global flags; grmps help assistant is the orientation it sends."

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
			folder, err := a.toolFolder()
			if err != nil {
				return err
			}
			var logMu sync.Mutex
			run := func(ctx context.Context, class mcpserver.Class, args []string, input string) mcpserver.Output {
				var out, diagnostics bytes.Buffer
				err := Run(ctx, a.version, args, Streams{In: strings.NewReader(input), Out: &out, Err: &diagnostics}, toolEnvironment(a.env, class, folder))
				// A call stopped by the client, or by its disconnecting, may not
				// deliver its result, so a write's outcome and recovery steps
				// also go to the server log.
				if ctx.Err() != nil && diagnostics.Len() > 0 {
					logMu.Lock()
					_, _ = cmd.ErrOrStderr().Write(diagnostics.Bytes())
					logMu.Unlock()
				}
				return mcpserver.Output{Stdout: out.Bytes(), Stderr: diagnostics.Bytes(), Exit: ExitCode(err)}
			}
			options := mcpserver.Options{Version: a.version, Instructions: assistantTopic, Run: run, ShowEvidence: showEvidence(cmd.Root())}
			ctx, cancel := context.WithCancel(cmd.Context())
			defer cancel()
			if browserSetup {
				options.Setup, err = a.mcpBrowserSetup(ctx)
				if err != nil {
					return err
				}
			}
			return mcpserver.Serve(ctx, cmd.InOrStdin(), cmd.OutOrStdout(), options)
		},
	}
	command.Flags().BoolVar(&browserSetup, "browser-setup", false, "Offer local browser sign-in for the named GRAMPS_ACCOUNT")
	return command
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

// toolFolder is the folder GRAMPS_FOLDER gives the tool calls, with its links
// resolved, or "" without one. An app may pass an optional setting the user
// left empty as its ${...} placeholder, which names no folder either. The
// folder is kept apart from the session files, so no tool call can read a
// token or replace a login.
func (a *app) toolFolder() (string, error) {
	named := a.getenv("GRAMPS_FOLDER")
	if named == "" || strings.HasPrefix(named, "${") {
		return "", nil
	}
	if !filepath.IsAbs(named) {
		return "", fault.InvalidInput(errors.New("GRAMPS_FOLDER must be an absolute directory path"))
	}
	folder, err := filepath.EvalSymlinks(named)
	if err == nil {
		var info os.FileInfo
		if info, err = os.Stat(folder); err == nil && !info.IsDir() {
			err = errors.New("not a directory")
		}
	}
	if err != nil {
		return "", fault.InvalidInput(fmt.Errorf("GRAMPS_FOLDER must be an existing directory: %w", err))
	}
	sessions, err := connect.SessionDirectories(a.connection(a.timeout))
	if err != nil {
		return "", err
	}
	for _, directory := range sessions {
		if directory, err = resolveExisting(directory); err != nil {
			return "", err
		}
		if within(folder, directory) || within(directory, folder) {
			return "", fault.InvalidInput(fmt.Errorf("GRAMPS_FOLDER %s holds or lies in %s, where grmps keeps its logins; choose a folder for genealogy files only", folder, directory))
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
