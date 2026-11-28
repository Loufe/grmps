package cli

import (
	"context"
	"errors"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/spf13/cobra"
)

type oidcLoginOptions struct {
	provider, tree string
}

const oidcLoginHelp = "Gramps Web sends the browser back to its web interface, which uses up the login code, so the CLI cannot receive the session directly. After logging in on the web, save its tokens with auth import-token."

const oidcLoginExample = "  grmps auth oidc login --provider PROVIDER_ID"

func (a *app) oidcLoginCommand() *cobra.Command {
	opts := oidcLoginOptions{}
	cmd := &cobra.Command{
		Use:     "login",
		Short:   "Show the browser login URL for single sign-on",
		Long:    oidcLoginHelp,
		Example: oidcLoginExample,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := a.client(cmd.Context(), false)
			if err != nil {
				return err
			}
			value, err := runOIDCLogin(cmd.Context(), client, opts)
			if err != nil {
				return err
			}
			return a.outputValue(cmd, value)
		},
	}
	cmd.Flags().StringVar(&opts.provider, "provider", "", "OIDC provider ID")
	cmd.Flags().StringVar(&opts.tree, "tree", "", "Tree argument (required by multi-tree servers)")
	return cmd
}

func runOIDCLogin(ctx context.Context, client *gramps.Client, opts oidcLoginOptions) (*oidcLogin, error) {
	value, err := endpoint.OIDCConfig(ctx, client)
	if err != nil {
		return nil, err
	}
	if value["enabled"] != true {
		return nil, errors.New("OIDC is disabled on this server")
	}
	providers, _, err := value.ObjectsField("providers")
	if err != nil {
		return nil, err
	}
	if opts.provider == "" && len(providers) == 1 {
		opts.provider = providers[0].Str("id")
	}
	var selected resource.Object
	for _, provider := range providers {
		if provider.Str("id") == opts.provider && opts.provider != "" {
			if selected != nil {
				return nil, errors.New("native OIDC configuration repeats the selected provider")
			}
			selected = provider
		}
	}
	if selected == nil {
		return nil, fault.InvalidInput(errors.New("choose an available --provider from auth oidc providers"))
	}
	loginURL, err := gramps.OIDCLoginURL(selected.Str("login_url"), opts.provider, opts.tree)
	if err != nil {
		return nil, err
	}
	return &oidcLogin{LoginURL: loginURL, Next: "Complete browser login in the web UI, then import a private JWT pair with auth import-token."}, nil
}

// oidcLogin is the browser login URL for single sign-on and what to do after it; the CLI receives no callback and saves no session.
type oidcLogin struct {
	LoginURL             string `json:"login_url"`
	CLICallbackSupported bool   `json:"cli_callback_supported"`
	SessionSaved         bool   `json:"session_saved"`
	Next                 string `json:"next"`
}
