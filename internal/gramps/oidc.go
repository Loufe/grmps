package gramps

import (
	"errors"
	"net/url"
	"strings"
)

// OIDCLoginURL validates the native advertised URL without replacing its public
// origin or proxy prefix with this client's API address. It only returns a URL;
// no authentication, browser launch or cross-origin request is performed.
func OIDCLoginURL(advertised, provider, tree string) (string, error) {
	invalid := errors.New("server advertised an invalid native OIDC login URL")
	u, err := url.Parse(advertised)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.Opaque != "" || u.User != nil || u.Fragment != "" {
		return "", invalid
	}
	if validatePath(u.Path) != nil || !strings.HasSuffix(u.Path, "/api/oidc/login/") {
		return "", invalid
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil || provider == "" || len(query["provider"]) != 1 || query.Get("provider") != provider {
		return "", invalid
	}
	for key := range query {
		if key != "provider" && key != "tree" {
			return "", invalid
		}
	}
	if values, present := query["tree"]; present && (len(values) != 1 || values[0] == "") {
		return "", invalid
	}
	if tree != "" {
		if existing := query.Get("tree"); existing != "" && existing != tree {
			return "", errors.New("advertised OIDC login URL belongs to a different tree")
		}
		query.Set("tree", tree)
	}
	u.RawQuery = query.Encode()
	return u.String(), nil
}
