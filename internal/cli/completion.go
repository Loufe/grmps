package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/spf13/cobra"
)

// attachOfflineCompletion makes completion offline and value-only: flags and
// arguments complete only what their typed constructors or completeArg
// register where they are declared, and never fall back to filenames.
func attachOfflineCompletion(root *cobra.Command) {
	root.CompletionOptions.SetDefaultShellCompDirective(cobra.ShellCompDirectiveNoFileComp)
}

func registerCompletion(cmd *cobra.Command, flag string, complete cobra.CompletionFunc) {
	if err := cmd.RegisterFlagCompletionFunc(flag, complete); err != nil {
		panic(err)
	}
}

// attachReadEnumCompletion completes the manually bound native read flags of
// the read at apiPath from the embedded OpenAPI schema, without copying their
// value catalogs. Call it after the command declares its flags.
func attachReadEnumCompletion(cmd *cobra.Command, apiPath string) {
	parameters, err := resource.QueryOptionSchemas(apiPath, "get")
	if err != nil {
		panic(err)
	}
	for _, parameter := range parameters {
		flag := nativeFlagName(parameter.Str("name"))
		if cmd.Flags().Lookup(flag) == nil {
			continue
		}
		if _, registered := cmd.GetFlagCompletionFunc(flag); !registered {
			attachSchemaEnumCompletion(cmd, flag, parameter.Obj("schema"))
		}
	}
}

func attachSchemaEnumCompletion(cmd *cobra.Command, flag string, schema resource.Object) {
	choices := []string{}
	for _, target := range []resource.Object{schema, schema.Obj("items")} {
		values, _, err := target.ArrayField("enum")
		if err != nil {
			panic(err)
		}
		for _, value := range values {
			if text, ok := value.(string); ok && !slices.Contains(choices, text) {
				choices = append(choices, text)
			}
		}
	}
	if len(choices) > 0 {
		registerCompletion(cmd, flag, completeEnum(choices, schema.Str("type") == "array"))
	}
}

// schemaChoices lists the string enum of a pinned request schema property.
func schemaChoices(component, property string) []string {
	choices := []string{}
	for _, value := range schema.Component(component).Properties[property].Enum {
		choices = append(choices, value.(string))
	}
	if len(choices) == 0 {
		panic("no " + component + "." + property + " choices in the pinned API")
	}
	return choices
}

func completeEnum(choices []string, commaSeparated bool) cobra.CompletionFunc {
	choices = slices.Clone(choices)
	return func(_ *cobra.Command, _ []string, value string) ([]string, cobra.ShellCompDirective) {
		prefix, current := "", value
		if commaSeparated {
			if index := strings.LastIndex(value, ","); index >= 0 {
				prefix, current = value[:index+1], value[index+1:]
			}
		}
		completed := strings.Split(strings.TrimSuffix(prefix, ","), ",")
		result := []string{}
		for _, choice := range choices {
			if strings.HasPrefix(choice, current) && (!commaSeparated || !slices.Contains(completed, choice)) {
				result = append(result, prefix+choice)
			}
		}
		return result, cobra.ShellCompDirectiveNoFileComp
	}
}

func completeFile(_ *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
	return nil, cobra.ShellCompDirectiveDefault
}

func completeDirectory(_ *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
	return nil, cobra.ShellCompDirectiveFilterDirs
}

// FilterDirs treats the first candidate as the directory to search. A parent
// command can also contribute subcommands, so combine directory names with
// those candidates normally whenever a subcommand can match this prefix.
func completeParentDirectory(cmd *cobra.Command, args []string, value string) ([]string, cobra.ShellCompDirective) {
	childNames := []string{}
	matchingChild := false
	for _, child := range cmd.Commands() {
		if !child.IsAvailableCommand() {
			continue
		}
		for _, name := range append([]string{child.Name()}, child.Aliases...) {
			childNames = append(childNames, name)
			matchingChild = matchingChild || strings.HasPrefix(name, value)
		}
	}
	if !matchingChild {
		return completeDirectory(cmd, args, value)
	}
	directory, prefix := filepath.Split(value)
	readDirectory := directory
	if readDirectory == "" {
		readDirectory = "."
	}
	entries, err := os.ReadDir(readDirectory)
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	candidates := []string{}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, prefix) && !slices.Contains(childNames, name) && !strings.ContainsAny(name, "\t\r\n") && completionEntryIsDir(readDirectory, entry) {
			candidates = append(candidates, directory+name+"\tDirectory")
		}
	}
	return candidates, cobra.ShellCompDirectiveNoFileComp
}

func completionEntryIsDir(directory string, entry os.DirEntry) bool {
	if entry.IsDir() {
		return true
	}
	if entry.Type()&os.ModeSymlink != 0 {
		info, err := os.Stat(filepath.Join(directory, entry.Name()))
		return err == nil && info.IsDir()
	}
	return false
}

// Shell filename completion cannot preserve the @ input marker. List names
// here, without opening any file, and let each shell quote spaces in candidates.
func completeAtFile(_ *cobra.Command, _ []string, value string) ([]string, cobra.ShellCompDirective) {
	directive := cobra.ShellCompDirectiveNoFileComp
	if value == "" || value == "@-" {
		return []string{"@-"}, directive
	}
	if !strings.HasPrefix(value, "@") {
		return nil, directive
	}
	directory, prefix := filepath.Split(value[1:])
	readDirectory := directory
	if readDirectory == "" {
		readDirectory = "."
	}
	entries, err := os.ReadDir(readDirectory)
	if err != nil {
		return nil, directive
	}
	result := []string{}
	if directory == "" && (prefix == "" || prefix == "-") {
		result = append(result, "@-")
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, prefix) || strings.ContainsAny(name, "\t\r\n") {
			continue
		}
		candidate := "@" + directory + name
		if completionEntryIsDir(readDirectory, entry) {
			candidate += string(filepath.Separator)
			directive |= cobra.ShellCompDirectiveNoSpace
		}
		result = append(result, candidate)
	}
	return result, directive
}

// completeArg completes the positional argument at position with complete.
func completeArg(position int, complete cobra.CompletionFunc) cobra.CompletionFunc {
	return func(cmd *cobra.Command, args []string, value string) ([]string, cobra.ShellCompDirective) {
		if len(args) != position {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		return complete(cmd, args, value)
	}
}

// completeTypes completes record type names, optionally without tags.
func completeTypes(tags bool) cobra.CompletionFunc {
	choices := []string{}
	for _, kind := range resource.Types {
		if tags || kind != resource.Tags {
			choices = append(choices, kind.Name)
		}
	}
	return completeEnum(choices, false)
}
