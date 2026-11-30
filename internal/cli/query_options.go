package cli

import (
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

type nativeOptionBinding struct {
	flag  string
	value func() any
}

type nativeOptions struct {
	input       string
	assignments []string
	bindings    map[string]nativeOptionBinding
	textValues  bool // report options: keep --option values as strings, not JSON
}

// nativeFlagNames gives native parameters readable flag names; other
// parameters keep their native name with dashes for underscores.
var nativeFlagNames = map[string]string{
	"person":     "person-filter",
	"private":    "exclude-private",
	"skipkeys":   "omit-keys",
	"pagesize":   "page-size",
	"oldage":     "max-age-at-death",
	"oldmar":     "max-marriage-age",
	"oldmom":     "max-mother-age",
	"olddad":     "max-father-age",
	"oldunm":     "max-unmarried-age",
	"yngmar":     "min-marriage-age",
	"yngmom":     "min-mother-age",
	"yngdad":     "min-father-age",
	"wedder":     "max-spouses",
	"mxchildmom": "max-children-mother",
	"mxchilddad": "max-children-father",
	"lngwdw":     "max-widowhood",
	"hwdif":      "max-spouse-age-difference",
	"cspace":     "max-children-spacing",
	"cbspan":     "max-children-birth-span",
	"invdate":    "invalid-dates",
}

// nativeFlagName returns the flag bound to a native parameter.
func nativeFlagName(key string) string {
	if name := nativeFlagNames[key]; name != "" {
		return name
	}
	return strings.ReplaceAll(key, "_", "-")
}

func attachNativeOptions(cmd *cobra.Command, path, method string, skip []string) *nativeOptions {
	options := &nativeOptions{bindings: map[string]nativeOptionBinding{}}
	parameters, err := resource.QueryOptionSchemas(path, method)
	if err != nil {
		panic(err)
	}
	for _, parameter := range parameters {
		key := parameter.Str("name")
		omit := false
		for _, name := range skip {
			if key == name {
				omit = true
			}
		}
		if omit {
			continue
		}
		flag := nativeFlagName(key)
		usage := parameter.Str("description")
		schema := parameter.Obj("schema")
		var get func() any
		switch schema.Str("type") {
		case "boolean":
			value := new(bool)
			cmd.Flags().BoolVar(value, flag, schema["default"] == true, usage)
			get = func() any { return *value }
		case "integer":
			value := new(int64)
			initial, _ := strconv.ParseInt(schema.Str("default"), 10, 64)
			cmd.Flags().Int64Var(value, flag, initial, usage)
			get = func() any { return json.Number(strconv.FormatInt(*value, 10)) }
		case "number":
			// Keep the exact digits; the server validates the syntax.
			value := new(string)
			cmd.Flags().StringVar(value, flag, schema.Str("default"), usage)
			get = func() any { return json.Number(*value) }
		case "string":
			value := new(string)
			cmd.Flags().StringVar(value, flag, schema.Str("default"), usage)
			get = func() any { return *value }
		case "array":
			if schema.Obj("items").Str("type") != "string" {
				continue
			}
			value := new([]string)
			cmd.Flags().StringSliceVar(value, flag, nil, usage)
			get = func() any { return *value }
		default:
			continue
		}
		dropRepeatedDefault(cmd.Flags().Lookup(flag))
		options.bindings[key] = nativeOptionBinding{flag, get}
		attachSchemaEnumCompletion(cmd, flag, schema)
	}
	inputFlag(cmd, &options.input, "options", "Option object, @FILE or @-")
	cmd.Flags().StringArrayVar(&options.assignments, "option", nil, "Set KEY=JSON_OR_STRING (repeatable; last wins)")
	return options
}

func (options *nativeOptions) values(cmd *cobra.Command) (resource.Object, error) {
	result := resource.Object{}
	if options.input != "" {
		var err error
		if result, err = decodeFlag[resource.Object](cmd, "options", options.input); err != nil {
			return nil, err
		}
		if result == nil {
			return nil, fault.InvalidInput(errors.New("--options must be an object"))
		}
	}
	for _, assignment := range options.assignments {
		key, value, ok := strings.Cut(assignment, "=")
		if !ok || key == "" {
			if options.textValues {
				return nil, fault.InvalidInput(errors.New("report option must be KEY=VALUE"))
			}
			return nil, fault.InvalidInput(errors.New("native option must be KEY=JSON_OR_STRING"))
		}
		var parsed any
		if options.textValues || jsoninput.DecodeStrict([]byte(value), &parsed) != nil {
			parsed = value
		}
		result[key] = parsed
	}
	for key, binding := range options.bindings {
		if cmd.Flags().Changed(binding.flag) {
			result[key] = binding.value()
		}
	}
	return result, nil
}

// dropRepeatedDefault removes a default the upstream description states when
// it equals the default that flag help already prints, keeping other notes
// such as a maximum.
func dropRepeatedDefault(flag *pflag.Flag) {
	if slices.Contains([]string{"", "0", "false", "[]"}, flag.DefValue) {
		return
	}
	if flag.DefValue == "true" {
		flag.Usage = strings.Replace(flag.Usage, "If true (default),", "If true,", 1)
	}
	for _, stated := range []string{"(default " + flag.DefValue, "(default: " + flag.DefValue} {
		flag.Usage = strings.Replace(flag.Usage, " "+stated+")", "", 1)
		flag.Usage = strings.Replace(flag.Usage, stated+", ", "(", 1)
	}
}
