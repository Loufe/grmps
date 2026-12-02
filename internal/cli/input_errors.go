package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// Capture the diagnostic format even when discovery or flag parsing stops
// before Cobra reaches that flag. pflag handles separators and values
// containing flag-like text, so request bodies cannot select an error format.
func requestedErrorFormat(cmd *cobra.Command, args []string) string {
	format := "text"
	flags := ignoredFlags(cmd, "error-format")
	flags.Var(enumValue{&format, errorFormats, false}, "error-format", "")
	_ = flags.Parse(args)
	return format
}

// ignoredFlags copies a command's flag syntax, except one name, for a scan
// before Cobra parses. It never sets command values or validates options.
func ignoredFlags(cmd *cobra.Command, except string) *pflag.FlagSet {
	flags := pflag.NewFlagSet(cmd.Name(), pflag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.ParseErrorsAllowlist.UnknownFlagsHandling = pflag.IgnoreUnknownFlag
	add := func(flag *pflag.Flag) {
		if flag.Name == except || flags.Lookup(flag.Name) != nil {
			return
		}
		copy := *flag
		copy.Value = ignoredFlagValue{}
		flags.AddFlag(&copy)
	}
	cmd.InheritedFlags().VisitAll(add)
	cmd.Flags().VisitAll(add)
	cmd.PersistentFlags().VisitAll(add)
	// Cobra adds --help only when it executes a command.
	if flags.Lookup("help") == nil && flags.ShorthandLookup("h") == nil {
		flags.BoolP("help", "h", false, "")
	}
	return flags
}

// commandLookupError distinguishes unknown commands from recognized commands
// that need a folder.
func commandLookupError(cmd *cobra.Command, args []string) error {
	if err := unknownSubcommand(cmd, args); err != nil {
		return err
	}
	for target := cmd; target != nil; target = target.Parent() {
		if reason := target.Annotations[missingFolderAnnotation]; reason != "" {
			return fault.InvalidInput(fmt.Errorf("%s requires access to local files, but %s", cmd.CommandPath(), reason))
		}
	}
	return nil
}

// Cobra checks unknown words only at the root, and would answer with the
// group's help and success.
func unknownSubcommand(cmd *cobra.Command, args []string) error {
	if cmd == nil || !cmd.HasParent() || cmd.Runnable() || !cmd.HasSubCommands() {
		return nil
	}
	flags := ignoredFlags(cmd, "")
	if flags.Parse(args) != nil {
		return nil
	}
	for _, word := range flags.Args() {
		if word == "help" {
			continue
		}
		message := fmt.Sprintf("unknown command %q for %q", word, cmd.CommandPath())
		if cmd.SuggestionsMinimumDistance <= 0 {
			cmd.SuggestionsMinimumDistance = 2
		}
		if suggestions := cmd.SuggestionsFor(word); len(suggestions) > 0 {
			message += "; did you mean " + strings.Join(suggestions, " or ") + "?"
		} else {
			message += "; see " + cmd.CommandPath() + " --help"
		}
		err := errors.New(message)
		if cmd.Hidden {
			return fault.InvalidInput(err)
		}
		return invalidCommandLine(err)
	}
	return nil
}

// commandLineError marks a command line of the wrong shape, found before any
// run function is entered: an unknown command, a flag or argument error, a
// missing required flag, a flag group or a second @- claim. A remote caller
// gets the command's usage with it.
type commandLineError struct{ error }

func (e commandLineError) Unwrap() error { return e.error }

// invalidCommandLine types err as invalid input in the command line's shape.
func invalidCommandLine(err error) error { return commandLineError{fault.InvalidInput(err)} }

type ignoredFlagValue struct{}

func (ignoredFlagValue) String() string   { return "" }
func (ignoredFlagValue) Set(string) error { return nil }
func (ignoredFlagValue) Type() string     { return "string" }

// Cobra supplies plain errors for flag and argument validation. Type those
// failures at the parsing boundary, before any command handler is entered. The
// root pre-run types its own validation errors, so --save filesystem failures
// keep their category.
func typeInputErrors(root *cobra.Command) {
	root.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		var unknown *pflag.NotExistError
		if errors.As(err, &unknown) {
			err = fmt.Errorf("%w; see %s --help", err, cmd.CommandPath())
		}
		return invalidCommandLine(err)
	})
	preRun := root.PersistentPreRunE
	root.PersistentPreRunE = func(cmd *cobra.Command, args []string) error {
		if err := cmd.ValidateRequiredFlags(); err != nil {
			return invalidCommandLine(err)
		}
		if err := cmd.ValidateFlagGroups(); err != nil {
			return invalidCommandLine(err)
		}
		if err := validateStdinClaims(cmd, args); err != nil {
			return invalidCommandLine(err)
		}
		return preRun(cmd, args)
	}
	var walk func(*cobra.Command)
	walk = func(cmd *cobra.Command) {
		if args := cmd.Args; args != nil {
			cmd.Args = func(cmd *cobra.Command, values []string) error {
				if err := args(cmd, values); err != nil {
					return argumentError(cmd, values, err)
				}
				return nil
			}
		}
		for _, child := range cmd.Commands() {
			walk(child)
		}
	}
	walk(root)
}

func argumentError(cmd *cobra.Command, values []string, err error) error {
	positions := strings.Fields(cmd.Use)[1:]
	for i, name := range positions {
		if strings.HasPrefix(name, "-") {
			positions = positions[:i]
			break
		}
	}
	if len(values) < len(positions) {
		name := positions[len(values)]
		if !strings.HasPrefix(name, "[") && !strings.HasPrefix(name, "-") {
			return invalidCommandLine(fmt.Errorf("missing %s argument; use %s --help", strings.TrimSuffix(name, "..."), cmd.CommandPath()))
		}
	}
	return invalidCommandLine(err)
}

// validateStdinClaims allows one @- per invocation, across flags and
// arguments, before any input is read.
func validateStdinClaims(cmd *cobra.Command, args []string) error {
	claims := []string{}
	cmd.Flags().Visit(func(flag *pflag.Flag) {
		values := []string{flag.Value.String()}
		if list, ok := flag.Value.(pflag.SliceValue); ok {
			values = list.GetSlice()
		}
		for _, value := range values {
			if value == "@-" {
				claims = append(claims, "--"+flag.Name)
			}
		}
	})
	for _, arg := range args {
		if arg == "@-" {
			claims = append(claims, "argument @-")
		}
	}
	if len(claims) > 1 {
		return fmt.Errorf("only one input can read standard input (@-); %s all claim it", strings.Join(claims, ", "))
	}
	return nil
}

func validateRegularInput(cmd *cobra.Command, path string) error {
	file, err := fileinput.Open(cmd.Context(), path)
	if err != nil {
		return fmt.Errorf("read input file %q: %w", path, err)
	}
	return file.Close()
}
