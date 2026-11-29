package cli

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/Loufe/grmps/internal/connect"
	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/spf13/cobra"
)

type tokenSetupOptions struct {
	token, kind, username, tree string
}

const importTokenHelp = "--kind json reads credential JSON containing access_token and refresh_token, or sync_token, including files saved by auth sync-token create. The jwt and sync formats read a raw access token or device sync token. Tokens are read with --token @FILE or @-, never from arguments. An access token alone expires without renewal; a sync token is exchanged again when needed but allows fewer commands."

const importTokenExample = "  grmps auth import-token --kind json --token @tokens.json\n  grmps auth import-token --kind json --token @- < laptop.json"

func (a *app) tokenSetupCommand() *cobra.Command {
	opts := tokenSetupOptions{}
	cmd := &cobra.Command{
		Use:     "import-token",
		Short:   "Check and save tokens from a private file or standard input",
		Long:    importTokenHelp,
		Example: importTokenExample,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			data, err := secretArgument(cmd.Context(), cmd.InOrStdin(), "token", opts.token)
			if err != nil {
				return err
			}
			var tokens gramps.Tokens
			switch opts.kind {
			case "json":
				if jsoninput.Decode(data, &tokens) != nil {
					return fault.InvalidInput(errors.New("invalid credential JSON; expected access_token/refresh_token or sync_token"))
				}
			case "jwt":
				tokens.Access = strings.TrimSpace(string(data))
			case "sync":
				tokens.Sync = strings.TrimSpace(string(data))
			}
			if tokens == (gramps.Tokens{}) || (tokens.Sync != "" && (tokens.Access != "" || tokens.Refresh != "")) {
				return fault.InvalidInput(errors.New("provide JWT credentials or one persistent sync token"))
			}
			return a.saveVerifiedSession(cmd, tokens, opts.username, opts.tree)
		},
	}
	inputFlag(cmd, &opts.token, "token", "Credentials from a private file as @FILE, or @- for standard input")
	requireFlags(cmd, "token")
	enumFlag(cmd, &opts.kind, "kind", "json", "Credential format", []string{"json", "jwt", "sync"})
	cmd.Flags().StringVar(&opts.username, "username", "", "Require this server username")
	cmd.Flags().StringVar(&opts.tree, "tree", "", "Require this tree ID")
	return cmd
}

// checkSecretArgument requires a secret flag value to be @FILE or @-, so the
// secret itself never appears in the process list or shell history.
func checkSecretArgument(flag, value string) error {
	if path, ok := strings.CutPrefix(value, "@"); !ok || path == "" {
		return fault.InvalidInput(fmt.Errorf("--%s takes @FILE or @- (standard input), never the secret itself", flag))
	}
	return nil
}

// secretArgument reads the secret a flag names as @FILE or @-; a remote run
// reads @FILE only inside its folder.
func secretArgument(ctx context.Context, stdin io.Reader, flag, value string) ([]byte, error) {
	if err := checkSecretArgument(flag, value); err != nil {
		return nil, err
	}
	input := stdin
	if path := value[1:]; path != "-" {
		path, err := localFile(ctx, path)
		if err != nil {
			return nil, err
		}
		file, err := fileinput.Open(ctx, path)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, fmt.Errorf("credential file must be a readable regular file (use @- for streams): %w", err)
		}
		defer func() { _ = file.Close() }()
		input = file
	}
	data, err := readSecretInput(ctx, input, flag)
	if err != nil {
		return nil, fmt.Errorf("read --%s: %w", flag, err)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, fault.InvalidInput(fmt.Errorf("--%s input is empty", flag))
	}
	return data, nil
}

const maxSecretInputBytes = 1 << 20

func readSecretInput(ctx context.Context, input io.Reader, name string) ([]byte, error) {
	data, err := readStream(ctx, input, maxSecretInputBytes)
	if errors.Is(err, fileinput.ErrTooLarge) {
		return nil, fault.InvalidInput(fmt.Errorf("%s input exceeds 1 MiB", name))
	}
	return data, err
}

func (a *app) saveVerifiedSession(cmd *cobra.Command, tokens gramps.Tokens, username, tree string) error {
	login, err := connect.Open(a.connection(a.timeout))
	if err == nil {
		err = login.Load(cmd.Context())
	}
	if err != nil {
		return err
	}
	server, err := login.Server(true)
	if err != nil {
		return err
	}
	release, err := login.Lock(cmd.Context())
	if err != nil {
		return err
	}
	defer release()
	login.SetTokens(tokens)
	client, err := login.Client(server)
	if err != nil {
		return err
	}
	user, err := endpoint.CurrentUser(cmd.Context(), client)
	if err != nil {
		return credentialError(err)
	}
	if user.Str("name") == "" {
		return errors.New("server did not return a verified username")
	}
	if username != "" && user.Str("name") != username {
		return errors.New("credentials belong to a different username")
	}
	actual, err := endpoint.SessionTree(cmd.Context(), client)
	if err != nil {
		// A treeless site administrator can set up administration before creating
		// a tree. It must not claim a selection that the server cannot verify.
		claim, claimErr := client.TokenTree()
		var apiErr *gramps.APIError
		if tree != "" || claimErr != nil || claim != "" || !errors.As(err, &apiErr) || apiErr.StatusCode != 403 || roleName(user.Str("role")) != "admin" {
			return credentialError(err)
		}
	}
	if err := checkSessionTree(client, tree, actual); err != nil {
		return err
	}
	if err := login.CheckServer(cmd.Context(), client); err != nil {
		return err
	}
	login.URL, login.Username, login.Tree = server, user.Str("name"), actual
	if err := login.Save(); err != nil {
		return err
	}
	return a.outputValue(cmd, savedLogin{Account: login.Account, URL: server, Username: login.Username, savedTree: savedTree{Tree: actual, Config: login.Path, Verified: true}})
}

// savedLogin is a verified login saved for an account on a server.
type savedLogin struct {
	Account  string `json:"account"`
	URL      string `json:"url"`
	Username string `json:"username"`
	savedTree
}

// savedTree is the tree the server verified for a login and the session file that keeps it.
type savedTree struct {
	Tree     string `json:"tree"`
	Config   string `json:"config"`
	Verified bool   `json:"verified"`
}

// A misbehaving server must not echo submitted secrets in an authentication error.
func credentialError(err error) error { return endpoint.CredentialRequestError(err) }

// checkSessionTree requires the requested tree, when given, and the tree claim
// of client's access token to match the tree the server verified for the login.
func checkSessionTree(client *gramps.Client, requested, verified string) error {
	if requested != "" && requested != verified {
		return errors.New("credentials belong to a different tree; the server binds a login to the user's assigned tree, so use credentials for the intended tree")
	}
	if claim, err := client.TokenTree(); err != nil || claim != verified {
		return errors.New("token tree claim does not match the server-verified tree")
	}
	return nil
}

const treeSelectionHelp = "A login belongs to the tree the server assigned to the user; this checks TREE_ID matches and pins the account to it without changing the assignment. To work with another tree, log in to it under a separate --account."

const treeSelectionExample = "  grmps auth tree TREE_ID"

func (a *app) treeSelectionCommand() *cobra.Command {
	return &cobra.Command{
		Use:     "tree TREE_ID",
		Short:   "Confirm this account's tree and use it for every later request",
		Long:    treeSelectionHelp,
		Example: treeSelectionExample,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			connection := a.connection(a.timeout)
			if external, err := connection.Source(); err != nil || external.Name != "" {
				return cmp.Or(err, fmt.Errorf("this run's credentials come from %s; select a tree for a saved account instead", external.Name))
			}
			login, err := connect.Open(connection)
			if err != nil {
				return err
			}
			release, err := login.Lock(cmd.Context())
			if err != nil {
				return err
			}
			defer release()
			if err := login.Load(cmd.Context()); err != nil {
				return err
			}
			server, err := login.Server(true)
			if err != nil {
				return err
			}
			if login.URL != server {
				return errors.New("saved session belongs to a different server")
			}
			client, err := login.Client(server)
			if err != nil {
				return err
			}
			actual, err := endpoint.SessionTree(cmd.Context(), client)
			if err != nil {
				return err
			}
			if err := checkSessionTree(client, args[0], actual); err != nil {
				return err
			}
			login.Tree = actual
			if err := login.Save(); err != nil {
				return err
			}
			return a.outputValue(cmd, savedTree{Tree: actual, Config: login.Path, Verified: true})
		},
	}
}

const oidcProvidersExample = "  grmps auth oidc providers"

const oidcExchangeHelp = "Only for a custom web frontend that hands its login code to the CLI; the normal web interface uses the code itself. The code expires after two minutes and works once."

const oidcExchangeExample = "  grmps auth oidc exchange --username alex < code.txt"

func (a *app) oidcCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "oidc",
		Short: "Single sign-on details and login code exchange",
	}
	cmd.AddCommand(&cobra.Command{
		Use:     "providers",
		Short:   "Show the server's single sign-on providers",
		Example: oidcProvidersExample,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := a.client(cmd.Context(), false)
			if err != nil {
				return err
			}
			value, err := endpoint.OIDCConfig(cmd.Context(), client)
			if err != nil {
				return err
			}
			return a.outputValue(cmd, oidcProviderDetails(value))
		},
	})
	cmd.AddCommand(a.oidcLoginCommand())
	var username, expectedTree string
	exchange := &cobra.Command{
		Use:     "exchange",
		Short:   "Exchange a single sign-on login code read from standard input",
		Long:    oidcExchangeHelp,
		Example: oidcExchangeExample,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			data, err := readSecretInput(cmd.Context(), cmd.InOrStdin(), "login code")
			if err != nil {
				return err
			}
			if len(bytes.TrimSpace(data)) == 0 {
				return fault.InvalidInput(errors.New("login code input is empty"))
			}
			client, err := a.client(cmd.Context(), false)
			if err != nil {
				return err
			}
			tokens, err := client.ExchangeOIDCCode(cmd.Context(), strings.TrimSpace(string(data)))
			if err != nil {
				return credentialError(endpoint.OIDCCapabilityError(err))
			}
			return a.saveVerifiedSession(cmd, tokens, username, expectedTree)
		},
	}
	exchange.Flags().StringVar(&username, "username", "", "Require this server username")
	exchange.Flags().StringVar(&expectedTree, "tree", "", "Require this tree ID")
	cmd.AddCommand(exchange)
	return cmd
}

// oidcProviders augments the server discovery document with the CLI setup.
type oidcProviders struct {
	Config resource.Object `json:",embed"`
}

func oidcProviderDetails(config resource.Object) oidcProviders {
	const setup = "Native browser login returns to the web UI, which consumes the one-time code. Import a private JWT pair with auth import-token."
	config["cli_callback_supported"], config["cli_setup"] = false, setup
	return oidcProviders{Config: config}
}
