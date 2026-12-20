// Package gramps provides an HTTP client for the Gramps Web REST API.
// Genealogy records stay as JSON so new server fields are preserved.
package gramps

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Loufe/grmps/internal/jsoninput"
)

type Tokens struct {
	Access  string `json:"access_token,omitempty"`
	Refresh string `json:"refresh_token,omitempty"`
	Sync    string `json:"sync_token,omitempty"`
}

// Session is a login's state: its tokens and the server's Gramps Web API
// version read when they were obtained, "" when unknown.
type Session struct {
	Tokens        Tokens
	ServerVersion string
}

// defaultMaxResponseBytes bounds a buffered successful response. Full-record
// 1,000-record pages and transaction-history pages with old/new records stay
// far below it; anything larger should be paged or streamed with Into.
const defaultMaxResponseBytes int64 = 256 << 20

// Client is intended for sequential use. Callbacks can reload and persist a session.
type Client struct {
	base      *url.URL
	http      *http.Client
	userAgent string
	// timeout bounds each buffered request. A streamed exchange (Request.Into
	// or Request.OpenBody) instead uses it for each stall: no request-body
	// progress, no response headers or no further response bytes; the caller's
	// context bounds the whole transfer.
	timeout time.Duration
	// maxResponseBytes bounds a buffered successful body; responses copied to
	// Request.Into are not limited.
	maxResponseBytes int64
	// tokens starts as Config.Session.Tokens, which config no longer holds; only a
	// refresh, a reload of the saved session or a sign-in replaces it.
	tokens Tokens
	config Config
	// signedIn records that Config.SignIn replaced the login, which it does
	// once per client so a login the server refuses again is reported.
	signedIn bool
	// serverVersion is the server's Gramps Web API version, "" when unknown.
	serverVersion string
}

// Config is what a client is built with. Client has no method that reads or
// changes it afterwards, so code that holds a client cannot unpin its tree,
// replace its hooks or read its tokens.
type Config struct {
	// URL is the site's address or its /api base URL; Timeout must be positive.
	URL     string
	Timeout time.Duration
	// Version names the CLI to the server; "" sends dev.
	Version string
	// Session is the login session; the zero value builds a client without
	// one. Its ServerVersion is "" when unknown.
	Session Session
	// Tree pins authenticated requests and refreshes to a reviewed tree.
	Tree string
	// VerifiedVersion is the MAJOR.MINOR Gramps Web API release grmps is
	// verified against; New refuses any other form. A refresh reads the
	// server's version and refuses an older one, and request-shape errors name
	// a server version of another release (sendRequest).
	VerifiedVersion string
	// OnRefresh saves the refreshed session.
	OnRefresh func(Session) error
	// ReloadSession reads the same saved account after an authenticated 401.
	// Another command may have refreshed it while this client waited for a lock.
	ReloadSession func(context.Context) (Session, error)
	// LockRefresh serializes refresh and persistence for this saved account.
	// ReloadSession is checked again under this lock before sending a refresh.
	LockRefresh func(context.Context) (func(), error)
	// SignIn obtains and saves a new session when the server refuses the
	// refresh token, once per client, under LockRefresh.
	SignIn func(context.Context) (Session, error)
	// Versions gives the server's version before the client's first
	// authenticated request, for a session that never signs in or refreshes,
	// such as a GRAMPS_TOKEN access token, and OnVersionRead receives the
	// version when Versions first reads it.
	Versions      *VersionCache
	OnVersionRead func(version string)
	// OnRequest receives timings and safe metadata only, including auth/refresh
	// requests. Headers, query strings, credentials and bodies are excluded.
	OnRequest func(RequestMetric)
}

type RequestMetric struct {
	Method, Path                string
	Route                       string // path relative to the API base
	Status                      int
	Bytes                       int64
	Elapsed                     time.Duration
	Failed                      bool
	Started, Finished, Deadline time.Time
	Timeout                     time.Duration
	Phase                       string
	RequestWritten              bool
}

// Request is one API call. A body is sent as JSON unless ContentType is set.
// With Into set, a successful response body is copied there instead of being
// kept in memory. Requests with Into or OpenBody have no whole-request timeout,
// only the client's stall timeout. A failed copy is never retried: some
// artifact endpoints consume their file on download.
type Request struct {
	Method string
	Path   string
	Query  url.Values
	Body   []byte
	// OpenBody opens a fresh stream for each attempt, including authentication
	// replays after a 401. It must reproduce the same bytes. Body and
	// OpenBody are mutually exclusive. The client/transport closes each stream;
	// callers retain ownership of the backing file. No GetBody is supplied to
	// the transport, so it cannot replay a streaming write after a network error.
	// Streams must allow Close concurrently with Read and unblock a pending Read.
	OpenBody func() (io.ReadCloser, error)
	// ContentLength is the exact OpenBody length; -1 means unknown, 0 means empty.
	// Byte-slice bodies derive their length automatically.
	ContentLength int64
	ContentType   string
	// IfMatch applies the native conditional-write ETag check. It is carried
	// unchanged across authentication replays and is never logged.
	IfMatch string
	// Uncompressed asks for the response without content coding, whose ETag a
	// compressing proxy leaves as the server set it; Apache's mod_deflate, for
	// one, appends -gzip by default (DeflateAlterETag AddSuffix,
	// https://httpd.apache.org/docs/2.4/mod/mod_deflate.html#deflatealteretag),
	// and the server would refuse that suffix as If-Match.
	Uncompressed bool
	NoAuth       bool
	Into         io.Writer
	// FollowRedirect fetches the URL a 307 answer names, once and without
	// credentials, as a media archive download on S3 storage needs.
	FollowRedirect bool
	// Credential endpoints discard server-provided error text at decode time,
	// including partial response bodies in joined transport failures; only
	// validation messages of non-credential fields are kept.
	RedactResponse bool
}

type Response struct {
	Body       []byte
	Header     http.Header
	Size       int64
	StatusCode int
}

// requestBody lets cancellation unblock a pending Read while the transport
// remains responsible for normal closure. The underlying stream closes once.
type requestBody struct {
	io.ReadCloser
	once sync.Once
	err  error
}

func (b *requestBody) Close() error {
	b.once.Do(func() { b.err = b.ReadCloser.Close() })
	return b.err
}

// ResponseTooLargeError reports a buffered successful body over the client's
// response limit. The request itself may have succeeded on the server.
type ResponseTooLargeError struct {
	Method, Path string
	Limit        int64
}

func (e *ResponseTooLargeError) Error() string {
	limit := fmt.Sprintf("%d bytes", e.Limit)
	if e.Limit >= 1<<20 && e.Limit%(1<<20) == 0 {
		limit = fmt.Sprintf("%d MiB", e.Limit>>20)
	}
	return fmt.Sprintf("%s %s: response body exceeds the %s limit for buffered responses; request smaller pages or fewer fields, or stream it to a file", e.Method, e.Path, limit)
}

// StallError reports a streamed exchange that made no progress within the
// client timeout: no request-body progress, no response headers or no further
// response bytes. It matches context.DeadlineExceeded.
type StallError struct {
	Waiting string
	Timeout time.Duration
}

func (e *StallError) Error() string {
	return fmt.Sprintf("no %s for %s", e.Waiting, e.Timeout)
}

func (e *StallError) Is(target error) bool { return target == context.DeadlineExceeded }

// stallTimer cancels a streamed exchange that makes no progress within the
// client timeout. Request-body reads restart it from the transport's goroutine.
type stallTimer struct {
	mu      sync.Mutex
	timer   *time.Timer
	timeout time.Duration
	waiting string
	stopped bool
}

func newStallTimer(timeout time.Duration, waiting string, cancel context.CancelCauseFunc) *stallTimer {
	s := &stallTimer{timeout: timeout, waiting: waiting}
	s.timer = time.AfterFunc(timeout, func() {
		s.mu.Lock()
		waiting := s.waiting
		s.mu.Unlock()
		cancel(&StallError{Waiting: waiting, Timeout: timeout})
	})
	return s
}

// progress restarts the wait unless it has already fired or been stopped.
func (s *stallTimer) progress(waiting string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.stopped && s.timer.Stop() {
		s.waiting = waiting
		s.timer.Reset(s.timeout)
	}
}

// stop ends the wait and reports whether it stopped before firing.
func (s *stallTimer) stop() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return true
	}
	s.stopped = true
	return s.timer.Stop()
}

const (
	waitingRequestBody     = "request body progress"
	waitingResponseHeaders = "response headers"
)

// progressBody restarts the stall timer around each request-body Read, so a
// transport blocked writing to the connection stalls, and waits for response
// headers once the declared length or EOF has been read.
type progressBody struct {
	io.ReadCloser
	stall     *stallTimer
	remaining int64 // -1 when the length is unknown
}

func (b *progressBody) Read(p []byte) (int, error) {
	b.stall.progress(waitingRequestBody)
	n, err := b.ReadCloser.Read(p)
	if b.remaining > 0 {
		b.remaining -= min(int64(n), b.remaining)
	}
	waiting := waitingRequestBody
	if err != nil || b.remaining == 0 {
		waiting = waitingResponseHeaders
	}
	b.stall.progress(waiting)
	return n, err
}

// idleReader cancels a streamed response when a single Read waits longer than
// the idle timeout. Time spent writing to the destination does not count.
type idleReader struct {
	io.Reader
	timer *time.Timer
	idle  time.Duration
}

func (r *idleReader) Read(p []byte) (int, error) {
	r.timer.Reset(r.idle)
	defer r.timer.Stop()
	return r.Reader.Read(p)
}

// NormalizeURL accepts either the site's address or its /api base URL.
func NormalizeURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", errors.New("server URL must be an absolute http:// or https:// address")
	}
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", errors.New("server URL cannot contain credentials, a query, or a fragment")
	}
	if err := validatePath(u.Path); err != nil {
		return "", err
	}
	u.Path = strings.TrimRight(u.Path, "/")
	if !strings.HasSuffix(u.Path, "/api") {
		u.Path += "/api"
	}
	u.Path += "/"
	u.RawPath = ""
	u.Host = strings.ToLower(u.Host)
	return u.String(), nil
}

// New builds a client from config and its Writer, the only value that can
// send it a request Do refuses. No method returns the Writer later, so code
// handed only the client cannot change the tree or its settings.
func New(config Config) (*Client, Writer, error) {
	base, err := NormalizeURL(config.URL)
	if err != nil {
		return nil, Writer{}, err
	}
	if config.Timeout <= 0 {
		return nil, Writer{}, errors.New("timeout must be positive")
	}
	if !verifiedMinor.MatchString(config.VerifiedVersion) {
		return nil, Writer{}, fmt.Errorf("verified version %q is not a MAJOR.MINOR release", config.VerifiedVersion)
	}
	if config.Version == "" {
		config.Version = "dev"
	}
	u, _ := url.Parse(base)
	session := config.Session
	config.Session = Session{}
	client := &Client{
		base:             u,
		userAgent:        "grmps/" + config.Version,
		timeout:          config.Timeout,
		maxResponseBytes: defaultMaxResponseBytes,
		tokens:           session.Tokens,
		config:           config,
		serverVersion:    session.ServerVersion,
		http: &http.Client{
			// Timeouts come from each request context; see send.
			// Do not forward credentials or replay a write through a redirect.
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
	return client, Writer{client: client}, nil
}

// TokenTree reads the current access token's tree claim; see TokenTree.
func (c *Client) TokenTree() (string, error) { return TokenTree(c.tokens.Access) }

// TokenPermissions reads the current access token's scope; see
// TokenPermissions.
func (c *Client) TokenPermissions() ([]string, error) { return TokenPermissions(c.tokens.Access) }

// Login trades a username and password for a native JWT pair without
// changing the client's tokens; build a client with them to use them.
func (c *Client) Login(ctx context.Context, username, password string) (Tokens, error) {
	if username == "" || password == "" {
		return Tokens{}, errors.New("username and password are required")
	}
	body, _ := json.Marshal(map[string]string{"username": username, "password": password})
	resp, err := c.send(ctx, Request{Method: http.MethodPost, Path: "token/", Body: body, RedactResponse: true}, "", "")
	if err != nil {
		return Tokens{}, err
	}
	var tokens Tokens
	if jsoninput.Decode(resp.Body, &tokens) != nil || tokens.Access == "" || tokens.Refresh == "" {
		return Tokens{}, errors.New("login response did not contain an access and refresh token")
	}
	return tokens, nil
}

// ExchangeOIDCCode trades a one-time single sign-on login code for a native
// JWT pair without changing the client's tokens. Like Login, error responses
// are redacted.
func (c *Client) ExchangeOIDCCode(ctx context.Context, code string) (Tokens, error) {
	body, _ := json.Marshal(map[string]string{"code": code})
	resp, err := c.send(ctx, Request{Method: http.MethodPost, Path: "oidc/tokens/", Body: body, RedactResponse: true}, "", "")
	if err != nil {
		return Tokens{}, err
	}
	var tokens Tokens
	if jsoninput.Decode(resp.Body, &tokens) != nil || tokens.Access == "" || tokens.Refresh == "" {
		return Tokens{}, errors.New("OIDC exchange did not return a native JWT pair")
	}
	return tokens, nil
}

func (c *Client) refresh(ctx context.Context) error {
	if c.config.LockRefresh != nil {
		release, err := c.config.LockRefresh(ctx)
		if err != nil {
			return fmt.Errorf("lock session refresh: %w", err)
		}
		defer release()
		changed, err := c.reloadForRefresh(ctx)
		if err != nil || changed {
			return err
		}
	}
	if c.tokens.Refresh == "" && c.tokens.Sync == "" {
		return &SessionError{Message: "no refresh token in saved session; run auth login"}
	}
	request := Request{Method: http.MethodPost, Path: "token/refresh/", RedactResponse: true}
	if c.tokens.Sync != "" {
		request.Path = "token/sync/"
		request.Body, _ = json.Marshal(map[string]string{"token": c.tokens.Sync})
	}
	resp, err := c.send(ctx, request, c.tokens.Refresh, "")
	if refreshRefused(err) && c.config.SignIn != nil && !c.signedIn {
		return c.signIn(ctx)
	}
	if err != nil {
		return fmt.Errorf("refresh session (run auth login again if expired): %w", err)
	}
	var tokens Tokens
	if jsoninput.Decode(resp.Body, &tokens) != nil || tokens.Access == "" {
		return errors.New("refresh response did not contain an access token")
	}
	if tokens.Refresh == "" {
		tokens.Refresh = c.tokens.Refresh
	}
	tokens.Sync = c.tokens.Sync
	if err := c.checkTree(tokens.Access); err != nil {
		return err
	}
	version, err := c.checkVersion(ctx, tokens.Access)
	if err != nil {
		return err
	}
	if c.config.OnRefresh != nil {
		if err := c.config.OnRefresh(Session{Tokens: tokens, ServerVersion: version}); err != nil {
			return fmt.Errorf("save refreshed session: %w", err)
		}
	}
	c.tokens, c.serverVersion = tokens, version
	return nil
}

// refreshRefused reports a refresh the server refused as an unusable token:
// flask-jwt-extended answers 401 for an expired token and 422 for one it
// cannot verify, and the pinned server 401 for a removed user and 403 for a
// token a password change or disabled account revoked
// (api/resources/token.py:131-137).
func refreshRefused(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && slices.Contains([]int{http.StatusUnauthorized, http.StatusForbidden, http.StatusUnprocessableEntity}, apiErr.StatusCode)
}

// signIn replaces a login the server no longer refreshes with the one
// Config.SignIn obtains.
func (c *Client) signIn(ctx context.Context) error {
	c.signedIn = true
	session, err := c.config.SignIn(ctx)
	if err != nil {
		return err
	}
	if err := c.checkTree(session.Tokens.Access); err != nil {
		return err
	}
	c.tokens, c.serverVersion = session.Tokens, session.ServerVersion
	return nil
}

// reloadForRefresh adopts a session saved by another process while the refresh
// lock is held. A newer access token avoids sending another refresh request.
func (c *Client) reloadForRefresh(ctx context.Context) (bool, error) {
	if c.config.ReloadSession == nil {
		return false, nil
	}
	latest, err := c.config.ReloadSession(ctx)
	if err != nil {
		return false, fmt.Errorf("reload saved session: %w", err)
	}
	if latest.Tokens == (Tokens{}) {
		return false, &SessionError{Message: "saved login session was removed; run auth login"}
	}
	if err := c.checkTree(latest.Tokens.Access); err != nil {
		return false, err
	}
	changed := latest.Tokens.Access != "" && latest.Tokens.Access != c.tokens.Access
	c.tokens, c.serverVersion = latest.Tokens, latest.ServerVersion
	return changed, nil
}

// Methods lists the HTTP methods the API accepts.
var Methods = []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead, http.MethodOptions}

// Get fetches path with the current session.
func (c *Client) Get(ctx context.Context, path string, query url.Values) (*Response, error) {
	return c.Do(ctx, Request{Method: http.MethodGet, Path: path, Query: query})
}

// SafeMethod reports whether method is GET, HEAD or OPTIONS, which cannot
// change server state.
func SafeMethod(method string) bool {
	switch strings.ToUpper(method) {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	}
	return false
}

// Do sends one request with a safe method or a readOnlyOperations operation,
// and refuses any other before dispatch.
func (c *Client) Do(ctx context.Context, r Request) (*Response, error) {
	if !SafeMethod(r.Method) {
		route, query, err := resolve(r.Path, r.Query)
		if err != nil {
			return nil, &BeforeDispatchError{err}
		}
		if _, ok := findReadOnly(r.Method, route, query); !ok {
			return nil, &BeforeDispatchError{fmt.Errorf("%s %s may change the tree or its settings; send it with write.Session.Send", strings.ToUpper(r.Method), route)}
		}
	}
	return c.do(ctx, r)
}

// Writer sends requests that may change the tree or its settings. New returns
// it with its client; write.Runtime receives it from the code that built the
// client, and only write.Session sends with it.
type Writer struct{ client *Client }

// Client returns the writer's client, which sends reads.
func (w Writer) Client() *Client { return w.client }

// Do sends one request whose method may change server state and refuses a
// safe method, or a Writer that New did not return, before dispatch.
func (w Writer) Do(ctx context.Context, r Request) (*Response, error) {
	if w.client == nil {
		return nil, &BeforeDispatchError{errors.New("no client to write through")}
	}
	if SafeMethod(r.Method) {
		return nil, &BeforeDispatchError{fmt.Errorf("%s is a safe method; send it with Client.Do", r.Method)}
	}
	return w.client.do(ctx, r)
}

// do sends one request. An authenticated 401 can replay with a newer saved
// session, then refresh once if needed. Other failures are never retried.
func (c *Client) do(ctx context.Context, r Request) (*Response, error) {
	if r.OpenBody != nil && (r.Body != nil || r.ContentLength < -1) {
		return nil, &BeforeDispatchError{errors.New("streaming requests require no Body and ContentLength >= -1")}
	}
	r.Method = strings.ToUpper(r.Method)
	if !slices.Contains(Methods, r.Method) {
		return nil, &BeforeDispatchError{fmt.Errorf("unsupported HTTP method %q", r.Method)}
	}
	if r.NoAuth {
		return c.sendRequest(ctx, r, "")
	}
	if c.tokens == (Tokens{}) {
		return nil, &BeforeDispatchError{&SessionError{Message: NoSession}}
	}
	if c.tokens.Access == "" {
		if err := c.refresh(ctx); err != nil {
			return nil, &BeforeDispatchError{err}
		}
	}
	if err := c.checkTree(c.tokens.Access); err != nil {
		return nil, &BeforeDispatchError{err}
	}
	if err := c.readVersion(ctx); err != nil {
		return nil, &BeforeDispatchError{err}
	}
	resp, err := c.sendRequest(ctx, r, c.tokens.Access)
	if !unauthorizedAttempt(err) {
		return resp, err
	}
	resp, err, stop := c.replaySavedSession(ctx, r, resp, err)
	if stop || (c.tokens.Refresh == "" && c.tokens.Sync == "") {
		return resp, err
	}
	if err := c.refresh(ctx); err != nil {
		return nil, &BeforeDispatchError{err}
	}
	return c.sendRequest(ctx, r, c.tokens.Access)
}

// sendRequest sends a caller's request, whose 400 or 422 refusal, where a
// server's API drift shows, carries VersionNote. Sign-in, refresh and version
// reads send with no note: their refusals concern the session.
func (c *Client) sendRequest(ctx context.Context, r Request, token string) (*Response, error) {
	return c.send(ctx, r, token, VersionNote(c.serverVersion, c.config.VerifiedVersion))
}

// replaySavedSession retries an unauthorized request only when saved credentials
// changed. stop keeps load/check failures and a completed replay from refreshing.
func (c *Client) replaySavedSession(ctx context.Context, r Request, resp *Response, cause error) (*Response, error, bool) {
	if c.config.ReloadSession == nil {
		return resp, cause, false
	}
	latest, err := c.config.ReloadSession(ctx)
	if err != nil {
		return nil, &BeforeDispatchError{fmt.Errorf("reload saved session: %w", err)}, true
	}
	if latest.Tokens == (Tokens{}) {
		return nil, &BeforeDispatchError{&SessionError{Message: "saved login session was removed; run auth login"}}, true
	}
	if latest.Tokens == c.tokens {
		return resp, cause, false
	}
	if err := c.checkTree(latest.Tokens.Access); err != nil {
		return nil, &BeforeDispatchError{err}, true
	}
	c.tokens, c.serverVersion = latest.Tokens, latest.ServerVersion
	if c.tokens.Access == "" {
		return resp, cause, false
	}
	resp, err = c.sendRequest(ctx, r, c.tokens.Access)
	return resp, err, !unauthorizedAttempt(err)
}

func unauthorizedAttempt(err error) bool {
	var before *BeforeDispatchError
	var apiErr *APIError
	return !errors.As(err, &before) && errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusUnauthorized
}

func validatePath(path string) error {
	if strings.ContainsAny(path, "\\\x00") {
		return errors.New("API path contains an invalid character")
	}
	for _, segment := range strings.Split(path, "/") {
		if segment == "." || segment == ".." {
			return errors.New("API path cannot contain . or .. segments")
		}
	}
	return nil
}

// resolve splits an API path and its query into the route relative to /api/
// and the combined query arguments a request sends.
func resolve(path string, query url.Values) (string, url.Values, error) {
	p, err := url.Parse(path)
	if err != nil || p.IsAbs() || p.Host != "" || strings.HasPrefix(path, "//") || p.Fragment != "" {
		return "", nil, errors.New("API path must be relative to this server, without a fragment")
	}
	if err := validatePath(p.Path); err != nil {
		return "", nil, err
	}
	route := strings.TrimPrefix(p.Path, "/")
	route = strings.TrimPrefix(route, "api/")
	values, err := url.ParseQuery(p.RawQuery)
	if err != nil {
		return "", nil, errors.New("invalid query string in API path")
	}
	for key, items := range query {
		values[key] = append(values[key], items...)
	}
	return route, values, nil
}

func (c *Client) endpoint(path string, query url.Values) (*url.URL, error) {
	route, values, err := resolve(path, query)
	if err != nil {
		return nil, err
	}
	u := *c.base
	u.Path += route
	u.RawQuery = values.Encode()
	return &u, nil
}

func (c *Client) send(ctx context.Context, r Request, token, note string) (response *Response, resultErr error) {
	u, err := c.endpoint(r.Path, r.Query)
	if err != nil {
		return nil, &BeforeDispatchError{err}
	}
	// Share the attempt deadline with stream closure and response reads, so a
	// request-body Read cannot stay blocked while the transport waits for its
	// writer to finish. An earlier caller deadline is retained. Streamed
	// exchanges have no whole-request deadline: a stall timer bounds upload
	// progress and the wait for headers, and an idle timer each response-body
	// Read, both cancelling with a cause.
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	streamed := r.Into != nil || r.OpenBody != nil
	var stall *stallTimer
	if streamed {
		waiting := waitingResponseHeaders
		if r.OpenBody != nil && r.ContentLength != 0 {
			waiting = waitingRequestBody
		}
		stall = newStallTimer(c.timeout, waiting, cancel)
		defer stall.stop()
	} else {
		var stop context.CancelFunc
		ctx, stop = context.WithTimeout(ctx, c.timeout)
		defer stop()
	}
	a := startAttempt(ctx, r.Method, u.Path, c.base.Host, c.timeout)
	ctx = a.ctx
	defer func() {
		metric := a.finish()
		metric.Route = u.Path[len(c.base.Path):]
		metric.Failed = resultErr != nil
		if c.config.OnRequest != nil {
			c.config.OnRequest(metric)
		}
	}()
	if err := ctx.Err(); err != nil {
		return nil, &BeforeDispatchError{a.fail(err)}
	}
	var stream io.ReadCloser
	if r.OpenBody != nil {
		a.trace.advance(requestOpenBody)
		stream, err = openRequestBody(r)
		if err != nil {
			return nil, &BeforeDispatchError{a.fail(err)}
		}
		stop := context.AfterFunc(ctx, func() { _ = stream.Close() })
		defer stop()
		defer func() { _ = stream.Close() }()
	}
	var body io.ReadCloser
	if stream != nil {
		body = &progressBody{ReadCloser: stream, stall: stall, remaining: r.ContentLength}
	}
	req, err := c.newRequest(ctx, r, u, body, token)
	if err != nil {
		return nil, &BeforeDispatchError{err}
	}
	if err := ctx.Err(); err != nil {
		return nil, &BeforeDispatchError{a.fail(err)}
	}
	a.trace.advance(requestConnect)
	resp, err := c.http.Do(req)
	if err == nil && r.FollowRedirect && resp.StatusCode == http.StatusTemporaryRedirect {
		resp, err = c.followRedirect(ctx, a, resp)
	}
	if err == nil && streamed && !stall.stop() {
		// The stall timeout fired as the response arrived.
		_ = resp.Body.Close()
		err = context.Cause(ctx)
	}
	if err != nil {
		return nil, a.fail(err)
	}
	return c.receive(a, resp, r, streamed, cancel, note)
}

// followRedirect fetches the presigned URL a media archive download on S3
// storage redirects to (api/resources/export_media.py:116-122). The URL's
// signature authorizes it, so the request carries no credentials, and it
// must stay on HTTPS unless the server itself is plain HTTP. A failure then
// names the storage host.
func (c *Client) followRedirect(ctx context.Context, a *requestAttempt, resp *http.Response) (*http.Response, error) {
	_ = resp.Body.Close()
	target, err := resp.Location()
	if err != nil {
		return nil, fmt.Errorf("read the download redirect: %w", err)
	}
	if target.Scheme != "https" && target.Scheme != c.base.Scheme {
		return nil, fmt.Errorf("download redirect to %s refused: it leaves HTTPS", target.Scheme)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	a.host = target.Host
	req.Header.Set("User-Agent", c.userAgent)
	return c.http.Do(req)
}

func (c *Client) receive(a *requestAttempt, resp *http.Response, r Request, streamed bool, cancel context.CancelCauseFunc, note string) (*Response, error) {
	a.trace.advance(requestRead)
	defer func() { _ = resp.Body.Close() }()
	a.metric.Status = resp.StatusCode
	var responseBody io.Reader = resp.Body
	if streamed {
		idle := time.AfterFunc(c.timeout, func() { cancel(&StallError{Waiting: "response bytes", Timeout: c.timeout}) })
		idle.Stop()
		responseBody = &idleReader{Reader: resp.Body, timer: idle, idle: c.timeout}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, a.readAPIError(resp, responseBody, r.RedactResponse, note)
	}
	if r.Into != nil {
		return a.copyBody(resp, responseBody, r.Into)
	}
	return a.readBody(resp, responseBody, c.maxResponseBytes)
}

func openRequestBody(r Request) (io.ReadCloser, error) {
	stream, err := r.OpenBody()
	if err != nil {
		return nil, fmt.Errorf("open request body: %w", err)
	}
	if stream == nil {
		return nil, errors.New("request body factory returned a nil stream")
	}
	return &requestBody{ReadCloser: stream}, nil
}

// newRequest sends r.Body, or the opened stream when r.OpenBody is set.
func (c *Client) newRequest(ctx context.Context, r Request, u *url.URL, stream io.ReadCloser, token string) (*http.Request, error) {
	var body io.Reader = bytes.NewReader(r.Body)
	if stream != nil {
		body = stream
	}
	req, err := http.NewRequestWithContext(ctx, r.Method, u.String(), body)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	if stream != nil {
		req.ContentLength = r.ContentLength
		req.GetBody = nil
		if r.ContentLength == 0 {
			_ = stream.Close()
			req.Body = http.NoBody
		}
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.userAgent)
	if r.IfMatch != "" {
		req.Header.Set("If-Match", r.IfMatch)
	}
	if r.Uncompressed {
		req.Header.Set("Accept-Encoding", "identity")
	}
	switch {
	case r.ContentType != "":
		req.Header.Set("Content-Type", r.ContentType)
	case r.Body != nil || r.OpenBody != nil:
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return req, nil
}

// readAPIError reads a bounded unsuccessful response body into an APIError,
// keeping the server's explanation unless the response is redacted. A 400 or
// 422 refusal carries note.
func (a *requestAttempt) readAPIError(resp *http.Response, body io.Reader, redact bool, note string) error {
	data, readErr := io.ReadAll(io.LimitReader(body, maxAPIErrorBytes))
	if readErr == nil {
		a.trace.advance(requestComplete)
	}
	a.metric.Bytes = int64(len(data))
	message := http.StatusText(resp.StatusCode)
	summary, fields := errorDetails(data)
	switch details := errorText(summary, fields); {
	case redact:
		fields = withoutCredentials(fields)
		message = errorText(message, fields)
	case details != "":
		message = details
	case !json.Valid(data) && strings.HasPrefix(resp.Header.Get("Content-Type"), "text/plain") && utf8.Valid(data) && len(bytes.TrimSpace(data)) > 0:
		// Retain proxy diagnostics for ordinary data requests.
		message = strings.TrimSpace(string(data))
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		message = "redirect refused; use the endpoint's exact path (including any trailing slash)"
	}
	if resp.StatusCode != http.StatusBadRequest && resp.StatusCode != http.StatusUnprocessableEntity {
		note = ""
	}
	apiErr := &APIError{StatusCode: resp.StatusCode, Method: a.metric.Method, Path: a.metric.Path, Message: message, Fields: fields, LockHolder: lockHolder(data), Note: note}
	if readErr != nil {
		return errors.Join(apiErr, a.fail(readErr))
	}
	return apiErr
}

func (a *requestAttempt) copyBody(resp *http.Response, body io.Reader, into io.Writer) (*Response, error) {
	size, err := io.Copy(into, body)
	a.metric.Bytes = size
	if err != nil {
		return nil, a.fail(err)
	}
	a.trace.advance(requestComplete)
	return &Response{Header: resp.Header, Size: size, StatusCode: resp.StatusCode}, nil
}

func (a *requestAttempt) readBody(resp *http.Response, body io.Reader, limit int64) (*Response, error) {
	tooLarge := &ResponseTooLargeError{Method: a.metric.Method, Path: a.metric.Path, Limit: limit}
	if resp.ContentLength > limit {
		return nil, tooLarge
	}
	data, err := io.ReadAll(io.LimitReader(body, limit+1))
	a.metric.Bytes = int64(len(data))
	if err != nil {
		return nil, a.fail(err)
	}
	if int64(len(data)) > limit {
		return nil, tooLarge
	}
	a.trace.advance(requestComplete)
	return &Response{Body: data, Header: resp.Header, Size: int64(len(data)), StatusCode: resp.StatusCode}, nil
}

// BaseURL identifies the configured server API root.
func (c *Client) BaseURL() string { return c.base.String() }

// URL resolves an API path as a request would, for previews; it sends nothing.
func (c *Client) URL(path string, query url.Values) (*url.URL, error) {
	return c.endpoint(path, query)
}
