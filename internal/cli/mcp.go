package cli

import (
	"bytes"
	"context"
	"strings"
	"sync"

	"github.com/Loufe/grmps/internal/mcpserver"
	"github.com/spf13/cobra"
)

// mcpCommands are the top-level commands an assistant may reach, besides help
// and the help topics. A new command stays out until it is added here.
var mcpCommands = []string{
	"status", "search", "people", "families", "events", "places", "citations", "sources", "repositories", "media", "notes", "tags",
	"tasks", "history", "audit", "dna", "maps", "names", "types", "filters", "bookmarks", "statistics", "schema", "query-schema",
	"capabilities",
}

const mcpHelp = "Serves the tree to an AI assistant, such as Claude Desktop, over the Model Context Protocol on standard input and output. The app's server entry holds its configuration, as below: GRAMPS_URL, GRAMPS_USERNAME and GRAMPS_PASSWORD sign in without auth login, and a write may change 25 records unless GRAMPS_MAX_RECORD_CHANGES sets another limit. Each tool call runs one research command in this process, without local files, so mcp takes no global flags; grmps help assistant is the orientation it sends."

const mcpExample = `  grmps mcp
  {"mcpServers": {"gramps": {"command": "grmps", "args": ["mcp"], "env": {"GRAMPS_URL": "https://gramps.example.com", "GRAMPS_USERNAME": "assistant", "GRAMPS_PASSWORD": "PASSWORD"}}}}`

func (a *app) mcpCommand() *cobra.Command {
	return &cobra.Command{
		Use:     "mcp",
		Short:   "Serve the tree to an AI assistant over the Model Context Protocol",
		Long:    mcpHelp,
		Example: mcpExample,
		Args:    cobra.NoArgs,
		// Each tool call is a separate run that would not see global flags.
		Annotations: map[string]string{noGlobalFlagsAnnotation: "set the environment its tool calls read, such as GRAMPS_URL"},
		RunE: func(cmd *cobra.Command, _ []string) error {
			var logMu sync.Mutex
			run := func(ctx context.Context, class mcpserver.Class, args []string, input string) mcpserver.Output {
				var out, diagnostics bytes.Buffer
				err := Run(ctx, a.version, args, Streams{In: strings.NewReader(input), Out: &out, Err: &diagnostics}, toolEnvironment(a.env, class))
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
			options := mcpserver.Options{Version: a.version, Instructions: assistantTopic, Run: run}
			return mcpserver.Serve(cmd.Context(), cmd.InOrStdin(), cmd.OutOrStdout(), options)
		},
	}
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

// toolEnvironment is the environment of one tool call: the reachable
// commands, no local files, the writes its class allows and a write limit.
func toolEnvironment(env Environment, class mcpserver.Class) Environment {
	env.Scope = Scope{Commands: mcpCommands, Writes: toolWrites(class), Remote: true}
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
