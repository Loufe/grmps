package gramps

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"

	"github.com/Loufe/grmps/internal/jsoninput"
)

// The server version policy is in docs/design.md#rules.

// VersionError refuses a server whose Gramps Web API is older than the
// version grmps is verified against.
type VersionError struct{ Server, Verified string }

func (e *VersionError) Error() string {
	return fmt.Sprintf("the server runs Gramps Web API %s, older than %s, which grmps is verified against; upgrade the server or use an earlier grmps release", e.Server, e.Verified)
}

// release matches the MAJOR.MINOR.PATCH release that leads a version, such
// as the PEP 440 versions 3.24.0rc1, 3.25.0.post1 and 3.26.1.dev3.
var release = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)`)

// CompareReleases orders the releases leading two versions; ok is false when
// either has none.
func CompareReleases(a, b string) (order int, ok bool) {
	ra, okA := releaseOf(a)
	rb, okB := releaseOf(b)
	if !okA || !okB {
		return 0, false
	}
	return slices.Compare(ra, rb), true
}

// releaseOf returns the MAJOR, MINOR and PATCH numbers leading version.
func releaseOf(version string) ([]int, bool) {
	match := release.FindStringSubmatch(version)
	if match == nil {
		return nil, false
	}
	numbers := make([]int, 0, 3)
	for _, part := range match[1:] {
		n, err := strconv.Atoi(part)
		if err != nil {
			return nil, false
		}
		numbers = append(numbers, n)
	}
	return numbers, true
}

// VersionNote describes a known server version whose release is not
// verified's, or is "" when it is or the version is unknown.
func VersionNote(server, verified string) string {
	if order, ok := CompareReleases(server, verified); server == "" || ok && order == 0 {
		return ""
	}
	return fmt.Sprintf("the server runs Gramps Web API %s; grmps is verified against %s", server, verified)
}

// checkVersion reads the Gramps Web API version the server reports at
// metadata/server/, which needs a login but no tree, sending access, and
// refuses a server older than Config.VerifiedVersion.
func (c *Client) checkVersion(ctx context.Context, access string) (string, error) {
	verified := c.config.VerifiedVersion
	resp, err := c.send(ctx, Request{Method: http.MethodGet, Path: "metadata/server/"}, access)
	if err != nil {
		return "", fmt.Errorf("read server version: %w", err)
	}
	var metadata struct {
		API struct {
			Version string `json:"version"`
		} `json:"gramps_webapi"`
	}
	if jsoninput.Decode(resp.Body, &metadata) != nil || metadata.API.Version == "" {
		return "", errors.New("server metadata does not report its Gramps Web API version")
	}
	if order, ok := CompareReleases(metadata.API.Version, verified); ok && order < 0 {
		return "", &VersionError{Server: metadata.API.Version, Verified: verified}
	}
	return metadata.API.Version, nil
}

// ServerVersion reads the server's version with the client's login, refuses
// a server older than Config.VerifiedVersion and notes the version in the
// client's later request-shape errors. Servers before 3.23.0, which added the
// route (gramps-web-api 62ab3e7), answer 404, which it refuses as older.
func (c *Client) ServerVersion(ctx context.Context) (string, error) {
	version, err := c.checkVersion(ctx, c.tokens.Access)
	var apiErr *APIError
	switch {
	case errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound:
		return "", &VersionError{Server: "before 3.23.0", Verified: c.config.VerifiedVersion}
	case err == nil:
		c.serverVersion = version
	}
	return version, err
}

// readVersion takes the server's version from Config.ReadVersion before the
// client's first authenticated request, unless the client already knows it; a
// failed read is tried again by the next request.
func (c *Client) readVersion(ctx context.Context) error {
	if c.config.ReadVersion == nil || c.serverVersion != "" {
		return nil
	}
	version, err := c.config.ReadVersion(ctx, c.ServerVersion)
	c.serverVersion = version
	return err
}

// refreshedVersion reads the server's version with a refreshed access token
// when Config.VerifiedVersion is set. Only a reported older version stops
// the refresh; one that cannot be read, a 404 included, keeps the one
// already known.
func (c *Client) refreshedVersion(ctx context.Context, access string) (string, error) {
	if c.config.VerifiedVersion == "" {
		return c.serverVersion, nil
	}
	version, err := c.checkVersion(ctx, access)
	var older *VersionError
	switch {
	case errors.As(err, &older):
		return "", err
	case err != nil:
		return c.serverVersion, nil
	}
	return version, nil
}

// noteVersion adds VersionNote to a 400 or 422 response, the request-shape
// refusals where a server's API drift shows.
func (c *Client) noteVersion(err error) {
	var apiErr *APIError
	var before *BeforeDispatchError
	if c.config.VerifiedVersion == "" || errors.As(err, &before) || !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusBadRequest && apiErr.StatusCode != http.StatusUnprocessableEntity {
		return
	}
	apiErr.Note = VersionNote(c.serverVersion, c.config.VerifiedVersion)
}
