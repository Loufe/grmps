// Package connect opens the Gramps Web client for the selected account's
// saved login, or for the sign-in that a username and password in the
// environment keep in a session file of their own, and reads, saves and
// removes that login. Outside the test helpers it is the only package that
// reads session files or builds a client.
// It hands out a read client, a write runtime and, for the auth commands, the
// saved Login, whose tokens can be replaced but not read; never a
// gramps.Writer.
package connect

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Loufe/grmps/internal/config"
	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/lock"
)

// Options select the session and server and configure the clients and write
// runtimes opened for them.
type Options struct {
	// Getenv returns an environment variable, or "" when it is unset; nil reads none.
	Getenv func(string) string
	// ConfigDir is the OS configuration directory; GRAMPS_CONFIG_DIR overrides it.
	ConfigDir string
	// Account, ConfigPath and URL override GRAMPS_ACCOUNT, GRAMPS_CONFIG and GRAMPS_URL.
	Account, ConfigPath, URL string
	// Version names the CLI to the server, and VerifiedVersion is the Gramps
	// Web API version it is verified against.
	Version, VerifiedVersion string
	// TokenVersions shares the server versions GRAMPS_TOKEN sessions read
	// among the clients given it; nil reads one per client.
	TokenVersions *TokenVersions
	// Timeout bounds each request; LockTimeout bounds each wait for the session or write lock.
	Timeout, LockTimeout time.Duration
	// Anonymous makes Client and Runtime open clients without credentials.
	Anonymous bool
	// OnRequest observes every request a client sends.
	OnRequest func(gramps.RequestMetric)
	// Diagnostics receives notices: waits for the write lock, the warning
	// before a sign-in sends a password over plain HTTP and the warning about
	// a server version grmps is not verified against.
	Diagnostics io.Writer
	// Operation names the write lock owner's command and Limits bound the
	// writes of a runtime.
	Operation string
	Limits    planmodel.PlanLimits
}

// Client opens the client for a read.
func Client(ctx context.Context, options Options) (*gramps.Client, error) {
	client, _, err := options.open(ctx)
	return client, err
}

// Runtime opens the write runtime, whose sessions alone send the client's
// changes under the shared write lock.
func Runtime(ctx context.Context, options Options) (write.Runtime, error) {
	_, writer, err := options.open(ctx)
	if err != nil {
		return write.Runtime{}, err
	}
	path, err := LockPath(options)
	if err != nil {
		return write.Runtime{}, err
	}
	runtime := write.NewRuntime(writer, path)
	runtime.LockTimeout, runtime.Diagnostics, runtime.Limits = options.LockTimeout, options.Diagnostics, options.Limits
	runtime.Owner = lock.Owner{Account: options.account(), Operation: options.Operation}
	return runtime, nil
}

// LockPath is the write lock and native mutation fence that every session
// shares, including sessions selected by --config or GRAMPS_CONFIG.
func LockPath(options Options) (string, error) { return options.shared("write.lock") }

// SessionDirectories are the directories that hold this run's logins: the
// configuration root every session shares and that of the selected session.
func SessionDirectories(options Options) ([]string, error) {
	selected, err := options.path()
	if err != nil {
		return nil, err
	}
	root, err := options.shared("")
	if err != nil {
		return nil, err
	}
	return []string{root, filepath.Dir(selected)}, nil
}

// shared is the file name in the configuration root that every session
// shares, after checking the session selection.
func (o Options) shared(name string) (string, error) {
	if _, err := o.path(); err != nil {
		return "", err
	}
	base, err := o.location().DefaultPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(base), name), nil
}

// Source is where a run's credentials come from when the environment
// supplies them. Named sessions never borrow them, and GRAMPS_TOKEN takes
// precedence over a username and password.
type Source struct {
	// Name is "GRAMPS_TOKEN", SignInSource or "" for the selected session.
	Name string
	// Username and Path are a sign-in's username and session file.
	Username, Path string
}

// SignInSource names the environment variables of a sign-in.
const SignInSource = "GRAMPS_USERNAME and GRAMPS_PASSWORD"

// Source reports where the environment supplies this run's credentials.
func (o Options) Source() (Source, error) {
	if o.externalToken() != "" {
		return Source{Name: "GRAMPS_TOKEN"}, nil
	}
	pair, err := o.signIn()
	if err != nil || pair == nil {
		return Source{}, err
	}
	path, err := o.signInPath(*pair)
	return Source{Name: SignInSource, Username: pair.username, Path: path}, err
}

// signInPath is the session file of the environment's sign-in, apart from the
// sessions auth login saves: one per server and username, so apps that sign
// in differently never replace each other's login. The server comes from
// --url or GRAMPS_URL, never a saved login, so the password goes only where
// this run names.
func (o Options) signInPath(pair credentials) (string, error) {
	value := o.url()
	if value == "" {
		return "", fault.InvalidInput(fmt.Errorf("set GRAMPS_URL or --url to sign in as %s", pair.username))
	}
	server, err := gramps.NormalizeURL(value)
	if err != nil {
		return "", fault.InvalidInput(err)
	}
	sum := sha256.Sum256([]byte(server + "\x00" + pair.username))
	return o.shared("environment-" + hex.EncodeToString(sum[:8]) + ".json")
}

// url is the server that --url or GRAMPS_URL names.
func (o Options) url() string { return cmp.Or(o.URL, o.getenv("GRAMPS_URL")) }

// credentials are a username and password the environment supplies.
type credentials struct{ username, password string }

// signIn returns GRAMPS_USERNAME and GRAMPS_PASSWORD when both supply an
// unnamed session that GRAMPS_TOKEN does not. GRAMPS_USERNAME alone stays
// auth login's default username.
func (o Options) signIn() (*credentials, error) {
	if o.account() != "" || o.externalToken() != "" {
		return nil, nil
	}
	username, password := o.getenv("GRAMPS_USERNAME"), o.getenv("GRAMPS_PASSWORD")
	switch {
	case password == "":
		return nil, nil
	case username == "":
		return nil, fault.InvalidInput(errors.New("GRAMPS_PASSWORD is set without GRAMPS_USERNAME; set both to sign in from the environment"))
	}
	return &credentials{username: username, password: password}, nil
}

func (o Options) getenv(key string) string {
	if o.Getenv == nil {
		return ""
	}
	return o.Getenv(key)
}

func (o Options) location() config.Location {
	return config.Location{Dir: o.getenv("GRAMPS_CONFIG_DIR"), OSDir: o.ConfigDir}
}

func (o Options) path() (string, error) {
	if err := o.checkAccountLock(); err != nil {
		return "", err
	}
	if o.ConfigPath != "" {
		return o.ConfigPath, nil
	}
	if account := o.account(); account != "" {
		return o.location().AccountPath(account)
	}
	if path := o.getenv("GRAMPS_CONFIG"); path != "" {
		return path, nil
	}
	return o.location().DefaultPath()
}

// checkAccountLock pins commands to the GRAMPS_ACCOUNT session when
// GRAMPS_ACCOUNT_LOCKED is set, so a stray --account or --config cannot
// borrow another identity.
func (o Options) checkAccountLock() error {
	if o.getenv("GRAMPS_ACCOUNT_LOCKED") == "" {
		return nil
	}
	locked := o.getenv("GRAMPS_ACCOUNT")
	if locked == "" {
		return fault.InvalidInput(errors.New("GRAMPS_ACCOUNT_LOCKED is set without GRAMPS_ACCOUNT"))
	}
	if o.ConfigPath != "" || (o.Account != "" && o.Account != locked) {
		return fault.InvalidInput(fmt.Errorf("this command is locked to account %q; GRAMPS_ACCOUNT_LOCKED refuses --config and other --account values", locked))
	}
	return nil
}

// Explicit flags override environment settings. Named sessions never borrow
// a shared GRAMPS_TOKEN or GRAMPS_CONFIG belonging to another account.
func (o Options) account() string {
	if o.Account != "" {
		return o.Account
	}
	if o.ConfigPath != "" {
		return ""
	}
	return o.getenv("GRAMPS_ACCOUNT")
}

func (o Options) externalToken() string {
	if o.account() != "" {
		return ""
	}
	return o.getenv("GRAMPS_TOKEN")
}

// newClient builds the client that config describes, with the options'
// timeout, version and request observer, and its Writer.
func (o Options) newClient(config gramps.Config) (*gramps.Client, gramps.Writer, error) {
	config.Timeout, config.Version, config.VerifiedVersion, config.OnRequest = o.Timeout, o.Version, o.VerifiedVersion, o.OnRequest
	return gramps.New(config)
}

// open builds the client from the selected session, or the environment's
// sign-in, and its Writer, which only Runtime keeps.
func (o Options) open(ctx context.Context) (*gramps.Client, gramps.Writer, error) {
	pair, err := o.signIn()
	var login *Login
	switch {
	case err != nil:
	case pair != nil:
		var path string
		path, err = o.signInPath(*pair)
		login = &Login{Path: path, options: o}
	default:
		login, err = Open(o)
	}
	if err == nil {
		err = login.Load(ctx)
	}
	if err != nil {
		return nil, gramps.Writer{}, err
	}
	server, err := login.Server(true)
	if err != nil {
		return nil, gramps.Writer{}, err
	}
	config := gramps.Config{URL: server}
	switch token := o.externalToken(); {
	case o.Anonymous:
	case token != "":
		config.Session.Tokens.Access, config.ReadVersion = token, o.tokenVersion(server)
	case pair != nil:
		config, err = login.signedIn(ctx, server, *pair)
	default:
		config, err = login.authenticated(server)
	}
	if err != nil {
		return nil, gramps.Writer{}, err
	}
	return o.newClient(config)
}

// TokenVersions holds the server versions that GRAMPS_TOKEN sessions read,
// so the runs that share it, such as grmps mcp's tool calls, read each
// server's version once. The zero value is ready to use.
type TokenVersions struct {
	// mu is held across a read, so concurrent first uses read once; the
	// request timeout bounds the wait.
	mu       sync.Mutex
	versions map[string]string
}

// tokenVersion gives a GRAMPS_TOKEN client, which never signs in or
// refreshes, the version of server before its first request, read once per
// TokenVersions: an older server is refused as at a sign-in, and another
// release warns when first read (docs/design.md#rules).
func (o Options) tokenVersion(server string) func(context.Context, func(context.Context) (string, error)) (string, error) {
	versions := cmp.Or(o.TokenVersions, &TokenVersions{})
	return func(ctx context.Context, read func(context.Context) (string, error)) (string, error) {
		versions.mu.Lock()
		defer versions.mu.Unlock()
		if version, ok := versions.versions[server]; ok {
			return version, nil
		}
		version, err := read(ctx)
		if err != nil {
			return "", err
		}
		o.warnVersion("", version)
		if versions.versions == nil {
			versions.versions = map[string]string{}
		}
		versions.versions[server] = version
		return version, nil
	}
}

// warnVersion prints gramps.VersionNote as a warning when the server's
// version is first recorded or changes from previous.
func (o Options) warnVersion(previous, version string) {
	if note := gramps.VersionNote(version, o.VerifiedVersion); version != previous && note != "" && o.Diagnostics != nil {
		// The warning is advisory; a closed diagnostics stream must not stop the command.
		_, _ = fmt.Fprintf(o.Diagnostics, "Warning: %s.\n", note)
	}
}

// Login is the selected session file and the login saved in it.
type Login struct {
	// Path is the session file.
	Path string
	// Account is the selected account; "" selects the default session.
	Account string
	// The saved login, read by Load and stored by Save, with the server's
	// version when its tokens were obtained. Its tokens can be replaced but
	// not read outside this package.
	URL, Username, Tree, ServerVersion string
	tokens                             gramps.Tokens
	options                            Options
}

// Open selects the session file without reading it.
func Open(options Options) (*Login, error) {
	path, err := options.path()
	if err != nil {
		return nil, err
	}
	return &Login{Path: path, Account: options.account(), options: options}, nil
}

// Load reads the saved login; a missing session file leaves it empty.
func (l *Login) Load(ctx context.Context) error {
	cfg, err := config.Load(ctx, l.Path)
	if err != nil {
		return err
	}
	l.URL, l.Username, l.Tree, l.ServerVersion, l.tokens = cfg.URL, cfg.Username, cfg.Tree, cfg.ServerVersion, cfg.Tokens
	return nil
}

// SetTokens replaces the login's tokens, for Save to store.
func (l *Login) SetTokens(tokens gramps.Tokens) { l.tokens = tokens }

// HasTokens reports whether the login has any tokens.
func (l *Login) HasTokens() bool { return l.tokens != (gramps.Tokens{}) }

// Save replaces the session file with the login.
func (l *Login) Save() error {
	return config.Save(l.Path, config.Config{URL: l.URL, Username: l.Username, Tree: l.Tree, Tokens: l.tokens, ServerVersion: l.ServerVersion})
}

// Remove deletes the session file.
func (l *Login) Remove() error { return config.Remove(l.Path) }

// Lock takes the session lock, which serializes saving, refreshing and
// removing the login across processes.
func (l *Login) Lock(ctx context.Context) (func(), error) {
	return lock.Session(ctx, l.Path+".session.lock", l.options.LockTimeout, nil)
}

// Server resolves the server URL from --url, GRAMPS_URL or the saved login.
// When none is set it fails if required and otherwise returns "".
func (l *Login) Server(required bool) (string, error) {
	value := cmp.Or(l.options.url(), l.URL)
	if value == "" && !required {
		return "", nil
	}
	if value == "" {
		return "", fault.InvalidInput(errors.New("set --url or GRAMPS_URL, or run auth login --url URL"))
	}
	server, err := gramps.NormalizeURL(value)
	return server, fault.InvalidInput(err)
}

// Client opens a read client for server that sends the login's tokens. A
// refresh replaces them without saving them, so Save stores the latest.
func (l *Login) Client(server string) (*gramps.Client, error) {
	client, _, err := l.options.newClient(gramps.Config{URL: server, Session: l.session(), OnRefresh: func(session gramps.Session) error {
		l.refreshed(session)
		return nil
	}})
	return client, err
}

// session is the login's tokens and server version.
func (l *Login) session() gramps.Session {
	return gramps.Session{Tokens: l.tokens, ServerVersion: l.ServerVersion}
}

// refreshed adopts a refreshed session.
func (l *Login) refreshed(session gramps.Session) {
	l.tokens = session.Tokens
	l.record(session.ServerVersion)
}

// CheckServer reads the server's version through client, which sends the
// login's tokens, refuses a server older than grmps is verified against and
// records the version for Save.
func (l *Login) CheckServer(ctx context.Context, client *gramps.Client) error {
	version, err := client.ServerVersion(ctx)
	if err == nil {
		l.record(version)
	}
	return err
}

// record keeps the server version read with the login's tokens, with the
// warning when it is first recorded or changes (docs/design.md#rules).
func (l *Login) record(version string) {
	l.options.warnVersion(l.ServerVersion, version)
	l.ServerVersion = version
}

// authenticated configures a client with the saved login for server. A
// refresh takes the session lock, adopts a login another process saved
// meanwhile and saves the refreshed tokens.
func (l *Login) authenticated(server string) (gramps.Config, error) {
	if l.URL != "" {
		savedURL, err := gramps.NormalizeURL(l.URL)
		if err != nil {
			return gramps.Config{}, &gramps.SessionError{Message: "invalid saved server URL; run auth login again"}
		}
		if savedURL != server {
			return gramps.Config{}, &gramps.SessionError{Message: "saved login belongs to a different server; run auth login for this URL, set GRAMPS_USERNAME and GRAMPS_PASSWORD, or set GRAMPS_TOKEN"}
		}
	}
	if l.URL == "" || !l.HasTokens() {
		message := gramps.NoSession
		switch {
		case l.Account != "":
			message = fmt.Sprintf("account %q has no login session; run auth login", l.Account)
		case l.options.getenv("GRAMPS_USERNAME") != "":
			message = "no login session, and GRAMPS_USERNAME is set without GRAMPS_PASSWORD; set both, run auth login or set GRAMPS_TOKEN"
		}
		return gramps.Config{}, &gramps.SessionError{Message: message}
	}
	config := l.refreshing(server)
	config.ReloadSession = func(ctx context.Context) (gramps.Session, error) { return l.reload(ctx, server) }
	return config, nil
}

// refreshing configures a client with the login for server. A refresh takes
// the session lock and saves the refreshed tokens.
func (l *Login) refreshing(server string) gramps.Config {
	return gramps.Config{
		URL: server, Session: l.session(), Tree: l.Tree, LockRefresh: l.Lock,
		OnRefresh: func(session gramps.Session) error {
			l.refreshed(session)
			return l.Save()
		},
	}
}

// signedIn configures a client with the environment's sign-in at server: the
// saved sign-in when it belongs to server and the username, otherwise a new
// one saved under the session lock, so concurrent first uses sign in once.
// When the server refuses the refresh token, the client signs in again.
func (l *Login) signedIn(ctx context.Context, server string, pair credentials) (gramps.Config, error) {
	if !l.signedInAs(server, pair.username) {
		release, err := l.Lock(ctx)
		if err != nil {
			return gramps.Config{}, err
		}
		defer release()
		if err := l.Load(ctx); err != nil {
			return gramps.Config{}, err
		}
		if !l.signedInAs(server, pair.username) {
			if err := l.signInAndSave(ctx, server, pair); err != nil {
				return gramps.Config{}, err
			}
		}
	}
	config := l.refreshing(server)
	config.ReloadSession = func(ctx context.Context) (gramps.Session, error) {
		return l.reloadSignIn(ctx, server, pair.username)
	}
	config.SignIn = func(ctx context.Context) (gramps.Session, error) {
		if err := l.signInAndSave(ctx, server, pair); err != nil {
			return gramps.Session{}, err
		}
		return l.session(), nil
	}
	return config, nil
}

// signedInAs reports whether the login holds tokens for username at server.
func (l *Login) signedInAs(server, username string) bool {
	saved, err := gramps.NormalizeURL(l.URL)
	return err == nil && saved == server && l.Username == username && l.HasTokens()
}

// signInAndSave signs in with the environment's credentials and saves the
// login; the caller holds the session lock. A refused sign-in names the
// variables to check and never the server's text, which could echo the
// password.
func (l *Login) signInAndSave(ctx context.Context, server string, pair credentials) error {
	if l.options.Diagnostics != nil {
		// The warning is advisory; a closed diagnostics stream must not stop the sign-in.
		_ = WarnInsecureLogin(l.options.Diagnostics, server)
	}
	tokens, err := l.exchange(ctx, server, pair.username, pair.password)
	var apiErr *gramps.APIError
	switch {
	case errors.As(err, &apiErr) && (apiErr.StatusCode == http.StatusUnauthorized || apiErr.StatusCode == http.StatusForbidden):
		return &gramps.SessionError{Message: fmt.Sprintf("sign-in as %s was refused; check GRAMPS_USERNAME and GRAMPS_PASSWORD", pair.username)}
	case err == nil:
		err = l.adopt(ctx, server, pair.username, tokens)
	}
	if err != nil {
		return fmt.Errorf("sign in as %s: %w", pair.username, err)
	}
	return l.Save()
}

// SignIn trades username and password for a login at server, which replaces
// the login's server, username, tree, server version and tokens for Save to
// store.
func (l *Login) SignIn(ctx context.Context, server, username, password string) error {
	tokens, err := l.exchange(ctx, server, username, password)
	if err != nil {
		return err
	}
	return l.adopt(ctx, server, username, tokens)
}

// exchange trades username and password for tokens at server. A failure
// carries no server text, which could echo the password.
func (l *Login) exchange(ctx context.Context, server, username, password string) (gramps.Tokens, error) {
	client, _, err := l.options.newClient(gramps.Config{URL: server})
	if err != nil {
		return gramps.Tokens{}, err
	}
	tokens, err := client.Login(ctx, username, password)
	var apiErr *gramps.APIError
	if errors.As(err, &apiErr) {
		return gramps.Tokens{}, apiErr.Redacted()
	}
	return tokens, err
}

// adopt checks the server's version with tokens, then makes them the login
// of username at server.
func (l *Login) adopt(ctx context.Context, server, username string, tokens gramps.Tokens) error {
	client, _, err := l.options.newClient(gramps.Config{URL: server, Session: gramps.Session{Tokens: tokens}})
	if err == nil {
		err = l.CheckServer(ctx, client)
	}
	if err != nil {
		return err
	}
	l.URL, l.Username, l.tokens = server, username, tokens
	l.Tree, _ = gramps.TokenTree(tokens.Access)
	return nil
}

// WarnInsecureLogin warns on out before a password is sent over plain HTTP
// to a server other than this computer.
func WarnInsecureLogin(out io.Writer, server string) error {
	warning := InsecureLogin(server)
	if warning == "" {
		return nil
	}
	_, err := fmt.Fprintf(out, "Warning: %s\n", warning)
	return err
}

// InsecureLogin returns the warning for a sign-in that would send a password
// over plain HTTP to a server other than this computer, or "" when there is
// none.
func InsecureLogin(server string) string {
	target, err := url.Parse(server)
	if err != nil || target.Scheme != "http" {
		return ""
	}
	host := target.Hostname()
	if strings.EqualFold(strings.TrimSuffix(host, "."), "localhost") {
		return ""
	}
	if address := net.ParseIP(host); address != nil && address.IsLoopback() {
		return ""
	}
	return fmt.Sprintf("HTTP sends your password without encryption to %s. Use HTTPS for remote servers.", target.Host)
}

// reload adopts the login saved for the same server, user and tree.
func (l *Login) reload(ctx context.Context, server string) (gramps.Session, error) {
	latest := &Login{Path: l.Path}
	if err := latest.Load(ctx); err != nil {
		return gramps.Session{}, err
	}
	if latest.URL == "" {
		return gramps.Session{}, &gramps.SessionError{Message: "saved login session was removed; run auth login"}
	}
	latestURL, err := gramps.NormalizeURL(latest.URL)
	if err != nil || latestURL != server || latest.Username != l.Username || latest.Tree != l.Tree {
		return gramps.Session{}, &gramps.SessionError{Message: "saved login server or user changed; run the command again"}
	}
	l.URL, l.Username, l.Tree, l.ServerVersion, l.tokens = latest.URL, latest.Username, latest.Tree, latest.ServerVersion, latest.tokens
	return l.session(), nil
}

// reloadSignIn adopts the sign-in saved for the same server, user and tree.
// When it was removed or replaced, the client keeps its own login, which its
// next refresh or sign-in saves again: the environment's credentials, not
// the file, authorize this session.
func (l *Login) reloadSignIn(ctx context.Context, server, username string) (gramps.Session, error) {
	latest := &Login{Path: l.Path}
	if err := latest.Load(ctx); err != nil {
		return gramps.Session{}, err
	}
	if latest.signedInAs(server, username) && latest.Tree == l.Tree {
		l.tokens, l.ServerVersion = latest.tokens, latest.ServerVersion
	}
	return l.session(), nil
}
