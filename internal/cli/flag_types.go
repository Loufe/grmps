package cli

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// Typed flag constructors declare a flag together with its shell completion
// and its value validation. Values are checked as they are parsed, so an
// invalid value is a usage error before any command runs. Completion never
// falls back to filenames unless a constructor here asks for it.

// requireFlags marks flags that cmd declares as required. An undeclared name
// is a programming error, so it panics instead of silently dropping the
// requirement.
func requireFlags(cmd *cobra.Command, names ...string) {
	for _, name := range names {
		if err := cmd.MarkFlagRequired(name); err != nil {
			panic(err)
		}
	}
}

// completedString declares a string flag on flags and registers its
// completion on cmd, which owns flags or inherits them.
func completedString(cmd *cobra.Command, flags *pflag.FlagSet, p *string, name, usage string, complete cobra.CompletionFunc) {
	flags.StringVar(p, name, "", usage)
	registerCompletion(cmd, name, complete)
}

// inputFlag declares a literal, @FILE or @- input.
func inputFlag(cmd *cobra.Command, p *string, name, usage string) {
	completedString(cmd, cmd.Flags(), p, name, usage, completeAtFile)
}

// pathFlag declares a local path on flags, completed on cmd. use is pathRead,
// pathSave or pathOutput; a remote run names the path only inside its folder.
func pathFlag(cmd *cobra.Command, flags *pflag.FlagSet, p *string, name, usage string, complete cobra.CompletionFunc, use string) {
	completedString(cmd, flags, p, name, usage, complete)
	annotate(flags, name, pathAnnotation, use)
}

// fileFlag declares a file the command reads.
func fileFlag(cmd *cobra.Command, p *string, name, usage string) {
	pathFlag(cmd, cmd.Flags(), p, name, usage, completeFile, pathRead)
}

// directoryFlag declares a directory the command reads.
func directoryFlag(cmd *cobra.Command, p *string, name, usage string) {
	pathFlag(cmd, cmd.Flags(), p, name, usage, completeDirectory, pathRead)
}

// savedFileFlag declares a file the command creates or changes.
func savedFileFlag(cmd *cobra.Command, p *string, name, usage string) {
	pathFlag(cmd, cmd.Flags(), p, name, usage, completeFile, pathSave)
}

// outputFlag declares a new file path, or - for standard output.
func outputFlag(cmd *cobra.Command, p *string, usage string) {
	pathFlag(cmd, cmd.Flags(), p, "output", usage, completeFile, pathOutput)
}

// enumFlag declares a string flag restricted to choices. The usage gains the
// choice list, so pass only its lead.
func enumFlag(cmd *cobra.Command, p *string, name, value, usage string, choices []string) {
	enumVar(cmd, cmd.Flags(), p, name, value, usage, choices)
}

// enumVar declares an enumFlag on flags and registers its completion on cmd,
// which owns flags or inherits them. A default of "" makes the flag optional,
// so an explicit empty value leaves it unset.
func enumVar(cmd *cobra.Command, flags *pflag.FlagSet, p *string, name, value, usage string, choices []string) {
	if value != "" && !slices.Contains(choices, value) {
		panic("default " + value + " of --" + name + " is not a choice")
	}
	*p = value
	flags.Var(enumValue{p, choices, value == ""}, name, enumUsage(usage, choices))
	registerCompletion(cmd, name, completeEnum(choices, false))
}

// changedFlag returns the flag's value when it was supplied, otherwise nil.
func changedFlag[T any](cmd *cobra.Command, name string, value T) *T {
	if !cmd.Flags().Changed(name) {
		return nil
	}
	return &value
}

// enumArrayFlag declares a repeatable flag taking one of choices per use.
func enumArrayFlag(cmd *cobra.Command, p *[]string, name, usage string, choices []string) {
	*p = nil
	cmd.Flags().Var(&enumList{values: p, choices: choices}, name, enumUsage(usage, choices))
	registerCompletion(cmd, name, completeEnum(choices, false))
}

// enumListFlag declares a repeatable comma-separated list of choices.
func enumListFlag(cmd *cobra.Command, p *[]string, name string, value []string, usage string, choices []string) {
	for _, choice := range value {
		if !slices.Contains(choices, choice) {
			panic("default " + choice + " of --" + name + " is not a choice")
		}
	}
	*p = slices.Clone(value)
	cmd.Flags().Var(&enumList{values: p, choices: choices, split: true}, name, enumUsage(usage, choices))
	registerCompletion(cmd, name, completeEnum(choices, true))
}

// enumValue is a string flag value restricted to choices. Set accepts a
// choice in any case, ignoring surrounding space, and stores its canonical
// spelling, so the choice list is written once for checks, usage and
// completion. An optional value also accepts "" to leave the flag unset.
type enumValue struct {
	value    *string
	choices  []string
	optional bool
}

func (v enumValue) Set(text string) error {
	if text == "" && v.optional {
		*v.value = ""
		return nil
	}
	choice, err := enumChoice(v.choices, text)
	if err != nil {
		return err
	}
	*v.value = choice
	return nil
}

func (v enumValue) String() string { return *v.value }
func (enumValue) Type() string     { return "string" }

// enumList is a repeatable enumValue. Like pflag's string slices, the first
// use replaces the default; split lists also take comma-separated choices.
type enumList struct {
	values       *[]string
	choices      []string
	split, given bool
}

func (v *enumList) Set(text string) error {
	parts := []string{text}
	if v.split {
		parts = strings.Split(text, ",")
		if text == "" {
			parts = nil
		}
	}
	values := []string{}
	if v.given {
		values = *v.values
	}
	for _, part := range parts {
		choice, err := enumChoice(v.choices, part)
		if err != nil {
			return fmt.Errorf("%q %w", part, err)
		}
		values = append(values, choice)
	}
	*v.values, v.given = values, true
	return nil
}

// String omits an empty list, so help shows no default for it.
func (v *enumList) String() string {
	if len(*v.values) == 0 {
		return ""
	}
	return "[" + strings.Join(*v.values, ",") + "]"
}

func (v *enumList) Type() string {
	if v.split {
		return "stringSlice"
	}
	return "stringArray"
}

func enumChoice(choices []string, text string) (string, error) {
	for _, choice := range choices {
		if strings.EqualFold(choice, strings.TrimSpace(text)) {
			return choice, nil
		}
	}
	return "", errors.New("must be " + choiceList(choices))
}

// enumUsage appends the choices to a flag's usage lead.
func enumUsage(lead string, choices []string) string {
	if lead == "" {
		return choiceList(choices)
	}
	return lead + ": " + choiceList(choices)
}

// choiceList writes choices as "a, b or c".
func choiceList(choices []string) string {
	if len(choices) < 2 {
		return strings.Join(choices, "")
	}
	return strings.Join(choices[:len(choices)-1], ", ") + " or " + choices[len(choices)-1]
}

// intRange is an int flag value bounded when it is set.
type intRange struct {
	value    *int
	min, max int
	message  string
}

func (v *intRange) Set(text string) error {
	parsed, err := strconv.ParseInt(text, 0, strconv.IntSize)
	if err != nil {
		return err
	}
	if int(parsed) < v.min || int(parsed) > v.max {
		return errors.New(v.message)
	}
	*v.value = int(parsed)
	return nil
}

func (v *intRange) String() string { return strconv.Itoa(*v.value) }
func (*intRange) Type() string     { return "int" }

func intRangeFlag(flags *pflag.FlagSet, p *int, name string, value, minimum, maximum int, message, usage string) {
	*p = value
	flags.Var(&intRange{p, minimum, maximum, message}, name, usage)
}

// positiveIntFlag declares an int flag that must be at least 1, such as a
// page number, page size or step.
func positiveIntFlag(cmd *cobra.Command, p *int, name string, value int, usage string) {
	intRangeFlag(cmd.Flags(), p, name, value, 1, math.MaxInt, "must be positive", usage)
}

// countLimitFlag declares a nonnegative --limit where 0 means unbounded.
func countLimitFlag(cmd *cobra.Command, p *int, usage string) {
	intRangeFlag(cmd.Flags(), p, "limit", 0, 0, math.MaxInt, "must be nonnegative (0 means unbounded)", usage)
	boundFlag(cmd, "limit", "complete", "--limit 0")
}

// boundAnnotation marks a flag that bounds a read. Its first value is the
// top-level result field that is false when the bound cut the result short;
// any others are flags or values that lift the bound.
const boundAnnotation = "grmps-bound"

// boundFlag marks the flag name as a bound of the read, which the read's
// continuation hint names when field is false.
func boundFlag(cmd *cobra.Command, name, field string, lift ...string) {
	if err := cmd.Flags().SetAnnotation(name, boundAnnotation, append([]string{field}, lift...)); err != nil {
		panic(err)
	}
}

// batchSizeFlag declares the records grouped per transaction.
func batchSizeFlag(cmd *cobra.Command, p *int, value int, usage string) {
	intRangeFlag(cmd.Flags(), p, "batch-size", value, 1, 100, "must be 1–100", usage)
}

// positiveDuration is a duration flag value that must be positive.
type positiveDuration struct{ value *time.Duration }

func (v positiveDuration) Set(text string) error {
	parsed, err := time.ParseDuration(text)
	if err != nil {
		return err
	}
	if parsed <= 0 {
		return errors.New("must be positive")
	}
	*v.value = parsed
	return nil
}

func (v positiveDuration) String() string { return v.value.String() }
func (positiveDuration) Type() string     { return "duration" }

// positiveDurationFlag declares a wait or interval that must be positive.
func positiveDurationFlag(flags *pflag.FlagSet, p *time.Duration, name string, value time.Duration, usage string) {
	*p = value
	flags.Var(positiveDuration{p}, name, usage)
}

// reviewHash is a --expect value checked as a review_hash when set.
type reviewHash struct{ value *string }

func (v reviewHash) Set(text string) error {
	if err := planmodel.ValidateReviewHash(text); err != nil {
		return err
	}
	*v.value = text
	return nil
}

func (v reviewHash) String() string { return *v.value }
func (reviewHash) Type() string     { return "string" }
