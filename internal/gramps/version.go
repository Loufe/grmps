package gramps

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"sync"

	"github.com/Loufe/grmps/internal/jsoninput"
)

// The server version policy is in docs/design.md#rules.

// VersionError refuses a server whose Gramps Web API is older than the
// version grmps is verified against.
type VersionError struct{ Server, Verified string }

func (e *VersionError) Error() string {
	return fmt.Sprintf("the server runs Gramps Web API %s, older than %s, which grmps is verified against; upgrade the server or use an earlier grmps release", e.Server, e.Verified)
}

// minorRelease matches the MAJOR.MINOR release that leads a version, such as
// the PEP 440 versions 3.24.0rc1, 3.25.0.post1 and 3.26.1.dev3; patch,
// pre-release, post-release and development parts never count.
var minorRelease = regexp.MustCompile(`^v?(\d+)\.(\d+)`)

// verifiedMinor is the form of Config.VerifiedVersion: a bare MAJOR.MINOR
// release, since grmps never pins a patch release.
var verifiedMinor = regexp.MustCompile(`^\d+\.\d+$`)

// compareMinors orders the MAJOR.MINOR releases leading two versions; ok is
// false when either has none.
func compareMinors(a, b string) (order int, ok bool) {
	ra, okA := minorOf(a)
	rb, okB := minorOf(b)
	if !okA || !okB {
		return 0, false
	}
	return slices.Compare(ra, rb), true
}

// minorOf returns the MAJOR and MINOR numbers leading version.
func minorOf(version string) ([]int, bool) {
	match := minorRelease.FindStringSubmatch(version)
	if match == nil {
		return nil, false
	}
	numbers := make([]int, 0, 2)
	for _, part := range match[1:] {
		n, err := strconv.Atoi(part)
		if err != nil {
			return nil, false
		}
		numbers = append(numbers, n)
	}
	return numbers, true
}

// SameMinor reports whether version is a release of the MAJOR.MINOR release
// minor.
func SameMinor(version, minor string) bool {
	order, ok := compareMinors(version, minor)
	return ok && order == 0
}

// VersionNote describes a known server version that is not a release of
// verified, or is "" when it is or the version is unknown.
func VersionNote(server, verified string) string {
	if server == "" || SameMinor(server, verified) {
		return ""
	}
	return fmt.Sprintf("the server runs Gramps Web API %s; grmps is verified against %s", server, verified)
}

// checkVersion reads the Gramps Web API version the server reports at
// metadata/server/, which needs a login but no tree, sending access, and
// refuses a server older than Config.VerifiedVersion. Servers before 3.23,
// which added the route (gramps-web-api 62ab3e7), answer 404, which it
// refuses as older. Every read follows this one rule: a sign-in, refresh or
// request whose read fails stops there (docs/design.md#rules).
func (c *Client) checkVersion(ctx context.Context, access string) (string, error) {
	verified := c.config.VerifiedVersion
	resp, err := c.send(ctx, Request{Method: http.MethodGet, Path: "metadata/server/"}, access)
	var apiErr *APIError
	switch {
	case errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound:
		return "", &VersionError{Server: "before 3.23", Verified: verified}
	case err != nil:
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
	if order, ok := compareMinors(metadata.API.Version, verified); ok && order < 0 {
		return "", &VersionError{Server: metadata.API.Version, Verified: verified}
	}
	return metadata.API.Version, nil
}

// ServerVersion reads the server's version with the client's login, as
// checkVersion does, and notes it in the client's later request-shape errors.
func (c *Client) ServerVersion(ctx context.Context) (string, error) {
	version, err := c.checkVersion(ctx, c.tokens.Access)
	if err == nil {
		c.serverVersion = version
	}
	return version, err
}

// VersionCache holds the server versions read for sessions that never sign
// in or refresh, such as a GRAMPS_TOKEN access token, so the clients
// configured with it, such as those of grmps mcp's tool calls, read each
// server's version once. The zero value is ready to use.
type VersionCache struct {
	mu    sync.Mutex
	reads map[string]*versionRead
}

// versionRead is one read of a server's version. Its result is set before
// done closes; cancelled marks a read its own caller's context stopped, which
// says nothing about the server.
type versionRead struct {
	done      chan struct{}
	version   string
	err       error
	cancelled bool
}

// version returns the version of c's server. The first caller reads it with
// ServerVersion and passes it to Config.OnVersionRead; callers arriving
// meanwhile wait for that read, or for their own context, and share its
// result. A failed read is not kept, so a later caller reads again.
func (v *VersionCache) version(ctx context.Context, c *Client) (string, error) {
	server := c.base.String()
	for {
		v.mu.Lock()
		read, waiting := v.reads[server]
		if !waiting {
			read = &versionRead{done: make(chan struct{})}
			if v.reads == nil {
				v.reads = map[string]*versionRead{}
			}
			v.reads[server] = read
		}
		v.mu.Unlock()
		if !waiting {
			return v.read(ctx, c, server, read)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-read.done:
		}
		if !read.cancelled {
			return read.version, read.err
		}
	}
}

// read performs read for c's server and publishes its result.
func (v *VersionCache) read(ctx context.Context, c *Client, server string, read *versionRead) (string, error) {
	version, err := c.ServerVersion(ctx)
	v.mu.Lock()
	read.version, read.err, read.cancelled = version, err, err != nil && ctx.Err() != nil
	if err != nil {
		delete(v.reads, server)
	}
	v.mu.Unlock()
	close(read.done)
	if err == nil && c.config.OnVersionRead != nil {
		c.config.OnVersionRead(version)
	}
	return version, err
}

// readVersion takes the server's version from Config.Versions before the
// client's first authenticated request, unless the client already knows it.
func (c *Client) readVersion(ctx context.Context) error {
	if c.config.Versions == nil || c.serverVersion != "" {
		return nil
	}
	version, err := c.config.Versions.version(ctx, c)
	c.serverVersion = version
	return err
}

// noteVersion adds VersionNote to a 400 or 422 response, the request-shape
// refusals where a server's API drift shows.
func (c *Client) noteVersion(err error) {
	var apiErr *APIError
	var before *BeforeDispatchError
	if errors.As(err, &before) || !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusBadRequest && apiErr.StatusCode != http.StatusUnprocessableEntity {
		return
	}
	apiErr.Note = VersionNote(c.serverVersion, c.config.VerifiedVersion)
}
