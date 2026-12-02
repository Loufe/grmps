package cli

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/settings"
	"github.com/spf13/cobra"
)

func (a *app) usersCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "users",
		Short: "List and manage user accounts (admin)",
	}
	cmd.AddCommand(a.adminReadCommand("user", "list"), a.adminReadCommand("user", "get"))
	for _, action := range []string{"create", "edit", "delete"} {
		cmd.AddCommand(a.adminMutationCommand("user", action))
	}
	return cmd
}

const serverSettingsHelp = "Credential values are always hidden, even with --result record. tree settings holds each tree's own settings."

func (a *app) serverSettingsCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "server-settings",
		Short: "Show and change server-wide settings (site admin)",
		Long:  serverSettingsHelp,
	}
	cmd.AddCommand(a.adminReadCommand("server-config", "list"), a.adminReadCommand("server-config", "get"), a.adminMutationCommand("server-config", "set"), a.adminMutationCommand("server-config", "delete"))
	return cmd
}

const permissionsHelp = "Reports what this account's token permits; the server's deployment and version can still refuse an operation. The API cannot delete trees."

const permissionsExample = "  grmps permissions"

func (a *app) permissionsCommand() *cobra.Command {
	return &cobra.Command{
		Use:     "permissions",
		Short:   "Show which administration and server-side operations this account may perform",
		Long:    permissionsHelp,
		Example: permissionsExample,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				return runAdminCapabilities(ctx, client)
			})
		},
	}
}

// adminCapabilities is what this account's token permits: the user, role and tree, its permissions and the operations they allow, the server settings administration can change, and the API schema version grmps checks them against.
type adminCapabilities struct {
	Username                string          `json:"username"`
	Role                    string          `json:"role"`
	Tree                    string          `json:"tree"`
	Permissions             []string        `json:"permissions"`
	Operations              map[string]bool `json:"operations"`
	ServerConfigurationKeys []string        `json:"server_configuration_keys"`
	APISchemaVersion        string          `json:"api_schema_version"`
}

func runAdminCapabilities(ctx context.Context, client *gramps.Client) (*adminCapabilities, error) {
	identity, err := endpoint.AdminIdentity(ctx, client)
	if err != nil {
		return nil, err
	}
	operations := map[string]bool{}
	for name, permissions := range endpoint.OperationPermissions {
		operations[name] = identity.Has(permissions...)
	}
	return &adminCapabilities{Username: identity.UserName(), Role: roleName(identity.User.Str("role")), Tree: identity.Tree, Permissions: identity.Permissions, Operations: operations, ServerConfigurationKeys: endpoint.ServerConfigKeys, APISchemaVersion: schema.OpenAPIVersion}, nil
}

type adminReadOptions struct {
	kind, action, target, tree, role string
}

func adminListHelp(plural string) string {
	return "Lists only the " + plural + " this account can see."
}

func (a *app) adminReadCommand(kind, action string) *cobra.Command {
	options := adminReadOptions{kind: kind, action: action}
	use := action + " TARGET"
	args := cobra.ExactArgs(1)
	if kind == "tree" || kind == "tree-config" || kind == "user" {
		use = action + " [TARGET|-]"
		args = cobra.MaximumNArgs(1)
	}
	if action == "list" {
		use = "list"
		args = cobra.NoArgs
	}
	noun := adminNouns[kind]
	short := "Show " + noun[0] + ", hiding credentials"
	if action == "list" {
		short = "List " + noun[1] + ", hiding credentials"
	}
	cmd := &cobra.Command{
		Use:     use,
		Short:   short,
		Example: adminExamples[kind+" "+action],
		Args:    args,
		RunE: func(cmd *cobra.Command, args []string) error {
			options.target = "-"
			if len(args) > 0 {
				options.target = args[0]
			}
			if err := options.validate(); err != nil {
				return err
			}
			return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
				return runAdminRead(ctx, client, options)
			})
		},
	}
	if action == "list" {
		cmd.Long = adminListHelp(noun[1])
	}
	if kind == "user" && action == "list" {
		cmd.Flags().StringVar(&options.tree, "tree", "", "Filter to this tree ID (other trees require site admin)")
		cmd.Flags().StringVar(&options.role, "role", "", "Comma-separated role IDs or names")
	}
	return cmd
}

// validate checks the target and gives a user list's --role filter as IDs.
func (o *adminReadOptions) validate() error {
	if o.action != "list" {
		_, err := endpoint.AdminPath(o.kind, o.target)
		return fault.InvalidInput(err)
	}
	if o.role == "" {
		return nil
	}
	ids := strings.Split(o.role, ",")
	for i, text := range ids {
		var err error
		if ids[i], err = roleID("role", text); err != nil {
			return err
		}
	}
	o.role = strings.Join(ids, ",")
	return nil
}

// runAdminRead reads one redacted target, or lists every visible one.
func runAdminRead(ctx context.Context, client *gramps.Client, options adminReadOptions) (output.Text, error) {
	kind := options.kind
	if options.action == "list" {
		return endpoint.AdminList(ctx, client, endpoint.AdminListOptions{Kind: kind, Tree: options.tree, Role: options.role})
	}
	value, err := endpoint.AdminRead(ctx, client, kind, options.target)
	if err != nil {
		return nil, err
	}
	if value == nil {
		return nil, errors.New("administration target does not exist")
	}
	return endpoint.AdminRedact(kind, options.target, value), nil
}

type adminMutationOptions struct {
	admin                  settings.AdminOptions
	input, value, password string
	// fields holds explicitly set native field flags by flag name.
	fields map[string]string
}

// adminFieldKind is how a field flag's value is sent.
type adminFieldKind int

const (
	adminText    adminFieldKind = iota
	adminInteger                // declared as an integer flag
	adminRole                   // role ID or name, sent as the native ID
)

// adminField is a native field flag of an administration write.
type adminField struct {
	native string
	kind   adminFieldKind
}

// adminFields describes each field flag by name.
var adminFields = map[string]adminField{
	"name":         {"name", adminText},
	"quota-people": {"quota_people", adminInteger},
	"quota-media":  {"quota_media", adminInteger},
	"min-role-ai":  {"min_role_ai", adminRole},
	"email":        {"email", adminText},
	"full-name":    {"full_name", adminText},
	"role":         {"role", adminRole},
	"tree":         {"tree", adminText},
	"new-name":     {"name_new", adminText},
}

// adminMutation is the flag set and help of one administration write.
type adminMutation struct {
	fields                         []string
	input, remove, value, password bool
	long                           string
}

// adminMutations lists every administration write by kind and action.
var adminMutations = map[string]adminMutation{
	"user create":          {fields: []string{"email", "full-name", "role", "tree"}, input: true, password: true, long: " The password is read with --password @FILE or @-, never from the command line."},
	"user edit":            {fields: []string{"email", "full-name", "role", "tree", "new-name"}, input: true},
	"user delete":          {},
	"server-config set":    {value: true},
	"server-config delete": {},
	"tree create":          {fields: []string{"name", "quota-people", "quota-media"}, input: true},
	"tree edit":            {fields: []string{"name", "quota-people", "quota-media", "min-role-ai"}, input: true},
	"tree enable":          {},
	"tree disable":         {},
	"tree-config edit":     {input: true, remove: true, long: " Only the top-level keys you supply change; --remove deletes keys."},
}

// adminNouns names each administration kind in help, singular then plural.
var adminNouns = map[string][2]string{
	"user":          {"a user account", "user accounts"},
	"server-config": {"a server setting", "server settings"},
	"tree":          {"a tree", "trees"},
	"tree-config":   {"a tree's settings", "tree settings"},
}

// adminExamples shows a typical command for each administration kind and action.
var adminExamples = map[string]string{
	"user list":            "  grmps users list",
	"user get":             "  grmps users get alex",
	"user create":          "  grmps users create alex --email alex@example.org --role editor --password @password.txt --dry-run",
	"user edit":            "  grmps users edit alex --role contributor --dry-run",
	"user delete":          "  grmps users delete alex --dry-run",
	"server-config list":   "  grmps server-settings list",
	"server-config get":    "  grmps server-settings get BASE_URL",
	"server-config set":    "  grmps server-settings set BASE_URL --value https://gramps.example.org --dry-run",
	"server-config delete": "  grmps server-settings delete BASE_URL --dry-run",
	"tree list":            "  grmps tree list",
	"tree get":             "  grmps tree get",
	"tree create":          "  grmps tree create archive --name 'Archive tree' --dry-run",
	"tree edit":            "  grmps tree edit TREE_ID --quota-media 500 --dry-run",
	"tree disable":         "  grmps tree disable TREE_ID --dry-run",
	"tree enable":          "  grmps tree enable TREE_ID --dry-run",
	"tree-config get":      "  grmps tree settings get",
	"tree-config edit":     "  grmps tree settings edit - --input @tree-config.json --dry-run",
}

const adminMutationHelp = "Preview with --dry-run, then confirm with --expect REVIEW_HASH. Credential values are hidden in all output."

func (a *app) adminMutationCommand(kind, action string) *cobra.Command {
	spec, ok := adminMutations[kind+" "+action]
	if !ok {
		panic("unknown administration write " + kind + " " + action)
	}
	options := adminMutationOptions{admin: settings.AdminOptions{Input: settings.AdminInput{Kind: kind, Action: action}}}
	cmd := &cobra.Command{
		Use:         action + " TARGET",
		Short:       commandAction(action) + " " + adminNouns[kind][0],
		Example:     adminExamples[kind+" "+action],
		Args:        cobra.ExactArgs(1),
		Annotations: map[string]string{"write": "true"},
		Long:        adminMutationHelp + spec.long,
		RunE: func(cmd *cobra.Command, args []string) error {
			options.admin.Input.Target = args[0]
			options.admin.Input.Patch = resource.Object{}
			if cmd.Flags().Changed("input") {
				var err error
				if options.admin.Input.Patch, err = decodeFlag[resource.Object](cmd, "input", options.input); err != nil {
					return err
				}
				if options.admin.Input.Patch == nil {
					return fault.InvalidInput(errors.New("--input must be a native JSON object"))
				}
			}
			fields, err := adminFieldFlags(cmd, spec.fields)
			if err != nil {
				return err
			}
			options.fields = fields
			if spec.value {
				if endpoint.SecretKey(args[0]) && !strings.HasPrefix(options.value, "@") {
					return fault.InvalidInput(errors.New("credential settings take --value @FILE or @-, never the secret itself"))
				}
				if strings.HasPrefix(options.value, "@") {
					body, err := secretArgument(cmd.Context(), cmd.InOrStdin(), "value", options.value)
					if err != nil {
						return err
					}
					options.value = strings.TrimRight(string(body), "\r\n")
				}
			}
			if spec.password {
				data, err := secretArgument(cmd.Context(), cmd.InOrStdin(), "password", options.password)
				if err != nil {
					return err
				}
				options.admin.Input.Password = strings.TrimRight(string(data), "\r\n")
			}
			request := options.request()
			if err := request.Input.Validate(); err != nil {
				return fault.InvalidInput(err)
			}
			return a.runWrite(cmd, func(ctx context.Context, runtime write.Runtime) (write.Result, error) {
				return runAdminMutation(ctx, runtime, options)
			})
		},
	}
	if spec.input {
		inputFlag(cmd, &options.input, "input", "JSON patch (literal, @FILE or @-); other fields are kept")
	}
	if spec.remove {
		cmd.Flags().StringSliceVar(&options.admin.Input.Remove, "remove", nil, "Explicit top-level configuration keys to remove")
	}
	for _, flag := range spec.fields {
		help := "New " + flag + " value"
		switch adminFields[flag].kind {
		case adminInteger:
			cmd.Flags().Int(flag, 0, help)
		case adminRole:
			cmd.Flags().String(flag, "", help+" (role ID or name)")
		default:
			cmd.Flags().String(flag, "", help)
		}
	}
	if spec.value {
		inputFlag(cmd, &options.value, "value", "Setting value, or @FILE or @- to read it from a private file or standard input (required for credential keys)")
		requireFlags(cmd, "value")
	}
	if spec.password {
		inputFlag(cmd, &options.password, "password", "The new user's password from a private file as @FILE, or @- for standard input")
		requireFlags(cmd, "password")
	}
	attachReviewFlags(cmd, expectRequired, &options.admin.DryRun, &options.admin.Expect, "Preview the change without sending it")
	return cmd
}

// adminFieldFlags returns the explicitly set field flags, with roles as IDs.
func adminFieldFlags(cmd *cobra.Command, flags []string) (map[string]string, error) {
	fields := map[string]string{}
	for _, flag := range flags {
		if !cmd.Flags().Changed(flag) {
			continue
		}
		text := cmd.Flag(flag).Value.String()
		if adminFields[flag].kind == adminRole {
			var err error
			if text, err = roleID(flag, text); err != nil {
				return nil, err
			}
		}
		fields[flag] = text
	}
	return fields, nil
}

// request returns the write with explicit field flags and defaults added to
// a fresh copy of the input patch.
func (o adminMutationOptions) request() settings.AdminOptions {
	request := o.admin
	input := &request.Input
	patch := maps.Clone(input.Patch)
	if patch == nil {
		patch = resource.Object{}
	}
	for flag, text := range o.fields {
		field := adminFields[flag]
		if field.kind == adminText {
			patch[field.native] = text
		} else {
			patch[field.native] = json.Number(text)
		}
	}
	if input.Kind == "tree" && input.Action == "create" {
		if _, ok := patch["name"]; !ok {
			patch["name"] = input.Target
		}
	}
	if input.Kind == "server-config" && input.Action == "set" {
		patch["value"] = o.value
	}
	input.Patch = patch
	return request
}

func runAdminMutation(ctx context.Context, runtime write.Runtime, options adminMutationOptions) (write.Result, error) {
	result, err := settings.Admin(ctx, runtime, options.request())
	if !options.admin.DryRun {
		result.Record = result.Record.Obj("record")
	}
	return result, err
}
