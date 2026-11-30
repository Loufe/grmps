package gramps

import (
	"encoding/base64"
	"errors"
	"strings"

	"github.com/Loufe/grmps/internal/jsoninput"
)

// TokenTree reads a routing claim, not an authorization decision. The server
// validates the signature; setup independently verifies trees/- with the server.
func TokenTree(access string) (string, error) {
	var claims struct {
		Tree string `json:"tree"`
	}
	err := decodeClaims(access, &claims)
	return claims.Tree, err
}

func (c *Client) checkTree(access string) error {
	if c.config.Tree == "" || access == "" {
		return nil
	}
	tree, err := TokenTree(access)
	if err != nil || tree != c.config.Tree {
		return &SessionError{Message: "access token tree differs from the selected tree; authenticate for the intended tree before continuing"}
	}
	return nil
}

// TokenPermissions reports native JWT scope for discovery. Callers must first
// authenticate with the server; this is not a local authorization decision.
func TokenPermissions(access string) ([]string, error) {
	var claims struct {
		Permissions []string `json:"permissions"`
	}
	if err := decodeClaims(access, &claims); err != nil {
		return nil, err
	}
	if claims.Permissions == nil {
		return []string{}, nil
	}
	return claims.Permissions, nil
}

func decodeClaims(access string, into any) error {
	parts := strings.Split(access, ".")
	if len(parts) != 3 {
		return errors.New("access token is not a JWT")
	}
	data, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return errors.New("invalid access token claims")
	}
	if jsoninput.Decode(data, into) != nil {
		return errors.New("invalid access token claims")
	}
	return nil
}
