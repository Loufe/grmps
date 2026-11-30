package cli

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

var completionHelp = map[string]string{
	"bash": `Load in the current Bash session:
  source <(grmps completion bash)
For new sessions, save the script in ~/.local/share/bash-completion/completions after creating that directory, as the example shows. Bash completion must be enabled.`,
	"zsh": `Initialize completion and load in the current Zsh session:
  autoload -U compinit; compinit
  source <(grmps completion zsh)
For new sessions, save the script as _grmps in a directory on $fpath, as the example shows, and initialize compinit after adding that directory.`,
	"fish": `Load in the current Fish session:
  grmps completion fish | source
For new sessions, create ~/.config/fish/completions and save the script there, as the example shows.`,
	"powershell": `Load in the current PowerShell session as the example shows. Add that line to $PROFILE to load completion in new sessions.`,
}

var completionExamples = map[string]string{
	"bash":       "  grmps completion bash > ~/.local/share/bash-completion/completions/grmps",
	"zsh":        "  grmps completion zsh > DIRECTORY/_grmps",
	"fish":       "  grmps completion fish > ~/.config/fish/completions/grmps.fish",
	"powershell": "  grmps completion powershell | Out-String | Invoke-Expression",
}

func completionCommand() *cobra.Command {
	group := &cobra.Command{
		Use:   "completion",
		Short: "Generate shell completion scripts without a login",
		Long:  "Completion suggests commands, flags, fixed choices and local paths, but not record IDs or other values from the server. Where an input takes text or @FILE, start the path with @ to complete it.",
	}
	for _, shell := range []string{"bash", "zsh", "fish", "powershell"} {
		var noDescriptions bool
		cmd := &cobra.Command{
			Use:     shell,
			Short:   "Generate completion for " + shell,
			Args:    cobra.NoArgs,
			Long:    completionHelp[shell],
			Example: completionExamples[shell],
			RunE: func(cmd *cobra.Command, _ []string) error {
				root, out := cmd.Root(), cmd.OutOrStdout()
				switch shell {
				case "bash":
					return root.GenBashCompletionV2(out, !noDescriptions)
				case "zsh":
					if noDescriptions {
						return root.GenZshCompletionNoDesc(out)
					}
					return root.GenZshCompletion(out)
				case "powershell":
					if noDescriptions {
						return root.GenPowerShellCompletion(out)
					}
					return root.GenPowerShellCompletionWithDesc(out)
				case "fish":
					var script bytes.Buffer
					if err := root.GenFishCompletion(&script, !noDescriptions); err != nil {
						return err
					}
					// Cobra 1.10.2 omits the option terminator when splitting a
					// single NoSpace candidate. Equals-form flag completions start
					// with --flag= and Fish otherwise parses them as split options.
					text := strings.ReplaceAll(script.String(), `string split --max 1 \t `, `string split --max 1 -- \t `)
					_, err := fmt.Fprint(out, text)
					return err
				}
				panic("unregistered completion shell")
			},
		}
		cmd.Flags().BoolVar(&noDescriptions, "no-descriptions", false, "Omit candidate descriptions")
		group.AddCommand(cmd)
	}
	return group
}
