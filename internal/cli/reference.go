package cli

import (
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// CommandReference renders the public command tree and its live Cobra usage.
// It has no timestamps or environment-dependent session settings.
func CommandReference() string {
	root := New("dev")
	root.InitDefaultHelpCmd()
	root.InitDefaultCompletionCmd()
	var commands []*cobra.Command
	var index strings.Builder
	var walk func(*cobra.Command, int)
	walk = func(cmd *cobra.Command, depth int) {
		cmd.InitDefaultHelpFlag()
		cmd.InitDefaultVersionFlag()
		commands = append(commands, cmd)
		fmt.Fprintf(&index, "%s- [%s](#%s): %s\n", strings.Repeat("  ", depth), cmd.CommandPath(), referenceAnchor(cmd), cmd.Short)
		for _, child := range cmd.Commands() {
			if !child.Hidden && (child.IsAvailableCommand() || child.IsAdditionalHelpTopicCommand() || child.Name() == "help") {
				walk(child, depth+1)
			}
		}
	}
	walk(root, 0)
	globals := pflag.NewFlagSet("globals", pflag.ContinueOnError)
	root.PersistentFlags().VisitAll(func(flag *pflag.Flag) {
		if !slices.Contains(writeOnlyGlobalFlags, flag.Name) {
			globals.AddFlag(flag)
		}
	})
	globalUsage := globals.FlagUsages()
	// This private command tree exists only for documentation. Hiding root
	// flags omits their repeated usage blocks without changing actual --help
	// or removing inherited flags owned by an intermediate command. Write-only
	// global flags stay visible, so write commands list them.
	root.PersistentFlags().VisitAll(func(flag *pflag.Flag) {
		flag.Hidden = !slices.Contains(writeOnlyGlobalFlags, flag.Name)
	})
	var out strings.Builder
	out.WriteString("# Command reference\n\nGenerated with `make docs` from Cobra. Edit command definitions, then regenerate.\nAccount setup and workflow guidance are in the [usage guide](usage.md).\n\n")
	out.WriteString("All commands accept these global flags; command-specific and inherited group flags appear below, write commands also list --max-record-changes, and plan-checking commands also list --max-image-uploads.\n\n## Global flags\n\n```text\n" + strings.TrimSpace(globalUsage) + "\n```\n\n")
	out.WriteString(index.String())
	for _, cmd := range commands {
		fmt.Fprintf(&out, "\n## %s\n\n", cmd.CommandPath())
		description := cmd.Long
		if description == "" {
			description = cmd.Short
		}
		out.WriteString(referenceText(description))
		if cmd.IsAdditionalHelpTopicCommand() {
			continue
		}
		if cmd.Annotations["write"] == "true" {
			out.WriteString("\nWrite command: see [grmps writes](#grmps-writes).\n")
		}
		out.WriteString("\n```text\n" + strings.TrimSpace(cmd.UsageString()) + "\n```\n")
	}
	return out.String()
}

// referenceText fences the indented example lines of a description, which
// Markdown would otherwise join into the surrounding prose.
func referenceText(description string) string {
	var out strings.Builder
	fenced := false
	for _, line := range strings.Split(strings.Trim(description, "\n"), "\n") {
		if indented := strings.HasPrefix(line, " "); indented != fenced {
			fence := "```\n"
			if indented {
				fence = "```text\n"
			}
			out.WriteString(fence)
			fenced = indented
		}
		out.WriteString(line + "\n")
	}
	if fenced {
		out.WriteString("```\n")
	}
	return out.String()
}

func referenceAnchor(cmd *cobra.Command) string {
	return strings.ReplaceAll(cmd.CommandPath(), " ", "-")
}
