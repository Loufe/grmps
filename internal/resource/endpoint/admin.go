package endpoint

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/schema"
)

// RoleNames lists the native role IDs starting at -2.
var RoleNames = []string{"unconfirmed", "disabled", "guest", "member", "contributor", "editor", "owner", "admin"}

func RoleName(code string) string {
	role, err := strconv.Atoi(code)
	if err != nil || role < -2 || role >= len(RoleNames)-2 || strconv.Itoa(role) != code {
		return ""
	}
	return RoleNames[role+2]
}

var ServerConfigKeys = []string{"EMAIL_HOST", "EMAIL_PORT", "EMAIL_HOST_USER", "EMAIL_HOST_PASSWORD", "DEFAULT_FROM_EMAIL", "BASE_URL", "FRONTEND_URL"}

// TreePath is the native path of a tree, its ID escaped as one path segment.
func TreePath(tree string) string { return "trees/" + url.PathEscape(tree) }

func AdminPath(kind, target string) (string, error) {
	if !resource.PathSegment(target, "\x00\r\n") {
		return "", errors.New("administration target must be one nonempty path component")
	}
	switch kind {
	case "tree":
		return TreePath(target), nil
	case "user":
		return "users/" + url.PathEscape(target) + "/", nil
	case "tree-config":
		return TreePath(target) + "/config", nil
	case "server-config":
		return "config/" + url.PathEscape(target) + "/", nil
	default:
		return "", errors.New("unknown administration kind")
	}
}

// ServerMetadata reads the native server, API and active database metadata.
func ServerMetadata(ctx context.Context, client *gramps.Client) (resource.Object, error) {
	return resource.ReadJSON[resource.Object](ctx, client, "metadata/", nil, "server returned invalid metadata")
}

// CurrentUser reads the authenticated account. Request errors are unchanged so
// callers can classify credential failures.
func CurrentUser(ctx context.Context, client *gramps.Client) (resource.Object, error) {
	return resource.ReadJSON[resource.Object](ctx, client, "users/-/", nil, "server returned an invalid account")
}

// AdminIdentity reads the active account and its token's permissions and tree.
func AdminIdentity(ctx context.Context, client *gramps.Client) (Identity, error) {
	user, err := CurrentUser(ctx, client)
	if err != nil {
		return Identity{}, err
	}
	if user.Str("name") == "" {
		return Identity{}, errors.New("server omitted administrative identity")
	}
	permissions, err := client.TokenPermissions()
	if err != nil {
		return Identity{}, err
	}
	slices.Sort(permissions)
	tree, err := client.TokenTree()
	if err != nil {
		return Identity{}, err
	}
	return Identity{Permissions: permissions, Server: client.BaseURL(), Tree: tree, User: user}, nil
}

func AdminRead(ctx context.Context, client *gramps.Client, kind, target string) (resource.Object, error) {
	path, err := AdminPath(kind, target)
	if err != nil {
		return nil, err
	}
	resp, err := client.Get(ctx, path, nil)
	if resource.IsNotFound(err) && (kind == "user" || kind == "server-config") {
		return nil, nil
	}
	if err != nil {
		return nil, AdminCapabilityError(err)
	}
	if kind == "server-config" {
		var value any
		if jsoninput.Decode(resp.Body, &value) != nil {
			return nil, errors.New("invalid native setting response")
		}
		return resource.Object{"value": value}, nil
	}
	return resource.DecodeJSON[resource.Object](resp.Body, "invalid administrative response")
}

// AdminListOptions selects an administration kind; Tree and Role filter
// user lists.
type AdminListOptions struct {
	Kind, Tree, Role string
}

// AdminList lists every target of a kind visible to the native token, with
// credentials redacted: the server's configuration object, or a complete
// listing of trees or users.
func AdminList(ctx context.Context, client *gramps.Client, options AdminListOptions) (output.Text, error) {
	kind := options.Kind
	path := map[string]string{"tree": "trees/", "user": "users/", "server-config": "config/"}[kind]
	query := url.Values{}
	if options.Tree != "" {
		query.Set("tree", options.Tree)
	}
	if options.Role != "" {
		query.Set("role", options.Role)
	}
	resp, err := client.Get(ctx, path, query)
	if err != nil {
		return nil, AdminCapabilityError(err)
	}
	if kind == "server-config" {
		value, err := resource.DecodeJSON[resource.Object](resp.Body, "invalid native configuration")
		if err != nil {
			return nil, err
		}
		return AdminRedact(kind, "", value), nil
	}
	records, err := resource.DecodeJSON[[]resource.Object](resp.Body, "invalid administration list")
	if err != nil {
		return nil, err
	}
	for i, r := range records {
		records[i] = AdminRedact(kind, "", r)
	}
	return adminRecords{Listing: resource.CompleteListing(records), kind: kind}, nil
}

func SecretKey(key string) bool {
	key = strings.ToLower(key)
	return strings.Contains(key, "password") || strings.Contains(key, "secret") || strings.Contains(key, "token")
}

// AdminRedact is applied even to full-record output and error recovery details.
func AdminRedact(kind, target string, value resource.Object) resource.Object {
	if value == nil {
		return nil
	}
	copy, err := resource.Clone(value)
	if err != nil {
		return resource.Object{"redacted": true}
	}
	var redact func(any)
	redact = func(value any) {
		switch value := value.(type) {
		case map[string]any:
			for k, v := range value {
				if SecretKey(k) {
					value[k] = "[redacted]"
				} else {
					redact(v)
				}
			}
		case []any:
			for _, item := range value {
				redact(item)
			}
		}
	}
	redact(map[string]any(copy))
	if kind == "server-config" && SecretKey(target) {
		copy["value"] = "[redacted]"
	}
	return copy
}

func AdminCapabilityError(err error) error {
	var api *gramps.APIError
	if errors.As(err, &api) {
		switch api.StatusCode {
		case 404, 405:
			return fmt.Errorf("native administration operation unavailable for this server version or deployment (CLI schema API %s): %w", schema.OpenAPIVersion, CredentialRequestError(err))
		case 403:
			return fmt.Errorf("native administration permission denied; check this account's role and token scope: %w", CredentialRequestError(err))
		default:
			return fmt.Errorf("native administration failed: %w", CredentialRequestError(err))
		}
	}
	return err
}
