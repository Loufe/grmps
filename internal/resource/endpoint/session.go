package endpoint

import (
	"context"
	"errors"
	"net/http"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

// SessionTree reads the native tree assigned to the client's credentials.
func SessionTree(ctx context.Context, client *gramps.Client) (string, error) {
	resp, err := client.Get(ctx, "trees/-", nil)
	if err != nil {
		return "", err
	}
	var tree resource.Object
	if jsoninput.Decode(resp.Body, &tree) != nil || tree.Str("id") == "" {
		return "", errors.New("server did not return a native tree ID")
	}
	return tree.Str("id"), nil
}

// OIDCConfig reads the server's public OIDC configuration.
func OIDCConfig(ctx context.Context, client *gramps.Client) (resource.Object, error) {
	resp, err := client.Do(ctx, gramps.Request{Method: http.MethodGet, Path: "oidc/config/", NoAuth: true})
	if err != nil {
		return nil, OIDCCapabilityError(err)
	}
	return resource.DecodeJSON[resource.Object](resp.Body, "invalid native OIDC configuration")
}

// OIDCCapabilityError explains servers without the native OIDC endpoints.
func OIDCCapabilityError(err error) error {
	var apiErr *gramps.APIError
	if errors.As(err, &apiErr) && (apiErr.StatusCode == http.StatusNotFound || apiErr.StatusCode == http.StatusMethodNotAllowed) {
		return errors.New("server does not support the native OIDC endpoint; use auth import-token or a supported server version")
	}
	return err
}
