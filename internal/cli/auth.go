package cli

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/Loufe/grmps/internal/connect"
	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource/endpoint"
)

func (a *app) authCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "auth",
		Short: "Manage login sessions and device sync credentials",
	}
	cmd.AddCommand(a.authLoginCommand(), a.tokenSetupCommand(), a.treeSelectionCommand(), a.oidcCommand(), a.syncTokenCommand(), a.authStatusCommand(), a.authLogoutCommand())
	return cmd
}

type loginOptions struct {
	username, tree, password string
}

const authLoginExample = "  grmps auth login --url https://gramps.example.org --username alex\n  grmps --account archive auth login --url https://gramps.example.org --username alex"

func (a *app) authLoginCommand() *cobra.Command {
	var options loginOptions
	cmd := &cobra.Command{
		Use:     "login",
		Short:   "Log in and save the session; prompts for the password without echoing",
		Example: authLoginExample,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.runLogin(cmd.Context(), cmd.InOrStdin(), a.diagnosticWriter(cmd), options)
		},
	}
	cmd.Flags().StringVarP(&options.username, "username", "u", "", "Account name (or GRAMPS_USERNAME; otherwise prompt)")
	inputFlag(cmd, &options.password, "password", "Password from a private file as @FILE, or @- for standard input (at most 1 MiB; trailing CR/LF stripped); otherwise prompt")
	cmd.Flags().StringVar(&options.tree, "tree", "", "Require this tree ID; does not change the user's server assignment")
	return cmd
}

// runLogin prompts on diagnostics for missing credentials, reading them from
// stdin, and saves the verified session.
func (a *app) runLogin(ctx context.Context, stdin io.Reader, diagnostics io.Writer, options loginOptions) error {
	login, err := connect.Open(a.connection(a.timeout))
	if err == nil {
		err = login.Load(ctx)
	}
	if err != nil {
		return err
	}
	user := options.username
	if user == "" {
		if login.Account != "" {
			user = login.Username
		} else {
			user = a.getenv("GRAMPS_USERNAME")
		}
	}
	if options.password != "" {
		if err := checkSecretArgument("password", options.password); err != nil {
			return err
		}
		if user == "" && options.password == "@-" {
			return fault.InvalidInput(errors.New("--username is required with --password @- when no login username is configured"))
		}
	}
	server, err := login.Server(true)
	if err != nil {
		return err
	}
	if user == "" {
		if _, err := fmt.Fprint(diagnostics, "Username: "); err != nil {
			return fmt.Errorf("write username prompt: %w", err)
		}
		line, err := readContextInput(ctx, stdin, func(input io.Reader) ([]byte, error) {
			line, err := bufio.NewReader(input).ReadString('\n')
			return []byte(line), err
		})
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		user = strings.TrimSpace(string(line))
	}
	if user == "" {
		return fault.InvalidInput(errors.New("username is required"))
	}
	if err := connect.WarnInsecureLogin(diagnostics, server); err != nil {
		return err
	}
	password, err := a.loginPassword(ctx, stdin, diagnostics, options.password)
	if err != nil {
		return err
	}
	if options.password != "" {
		password = bytes.TrimRight(password, "\r\n")
	}
	if err := login.SignIn(ctx, server, user, string(password)); err != nil {
		return err
	}
	if options.tree != "" {
		client, err := login.Client(server)
		if err != nil {
			return err
		}
		actual, err := endpoint.SessionTree(ctx, client)
		if err != nil {
			return err
		}
		if err := checkSessionTree(client, options.tree, actual); err != nil {
			return err
		}
		login.Tree = actual
	}
	release, err := login.Lock(ctx)
	if err != nil {
		return err
	}
	defer release()
	if err := login.Save(); err != nil {
		return err
	}
	// The saved session remains successful if its informational notice cannot be written.
	_, _ = fmt.Fprintf(diagnostics, "Logged in as %s. Session saved to %s.\n", user, login.Path)
	return nil
}

func (a *app) loginPassword(ctx context.Context, stdin io.Reader, diagnostics io.Writer, argument string) ([]byte, error) {
	if argument != "" {
		return secretArgument(ctx, stdin, "password", argument)
	}
	input, ok := stdin.(*os.File)
	if !ok || !term.IsTerminal(int(input.Fd())) {
		return nil, fault.InvalidInput(errors.New("password prompt requires a terminal; use --password @- when piping a password"))
	}
	if _, err := fmt.Fprint(diagnostics, "Password: "); err != nil {
		return nil, fmt.Errorf("write password prompt: %w", err)
	}
	password, err := readTerminalPassword(ctx, input)
	if a.errorFormat != "json" {
		_, newlineErr := fmt.Fprintln(diagnostics)
		err = errors.Join(err, newlineErr)
	}
	if err != nil {
		err = fmt.Errorf("read password: %w", err)
	}
	return password, err
}

type authStatusOptions struct {
	check bool
}

const authStatusExample = "  grmps auth status --check"

func (a *app) authStatusCommand() *cobra.Command {
	var options authStatusOptions
	cmd := &cobra.Command{
		Use:     "status",
		Short:   "Show the saved session without revealing tokens",
		Example: authStatusExample,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			result, err := a.runAuthStatus(cmd.Context(), options)
			if err != nil {
				return err
			}
			return a.outputValue(cmd, result)
		},
	}
	cmd.Flags().BoolVar(&options.check, "check", false, "Also confirm the session with the server and show its user and role")
	return cmd
}

// authStatus describes the saved session without its tokens: the account, server, user, credential source and session file, the saved tree, and the server's user and role with --check.
type authStatus struct {
	Account     string  `json:"account"`
	URL         string  `json:"url"`
	Username    string  `json:"username"`
	Credentials string  `json:"credentials"`
	Session     string  `json:"session"`
	Tree        *string `json:"tree,omitempty"`
	Config      string  `json:"config"`
	*sessionUser
}

// sessionUser is the user and role the server confirmed for the session.
type sessionUser struct {
	ServerUser string `json:"server_user"`
	Role       string `json:"role"`
}

func (a *app) runAuthStatus(ctx context.Context, options authStatusOptions) (*authStatus, error) {
	connection := a.connection(a.timeout)
	login, err := connect.Open(connection)
	if err == nil {
		err = login.Load(ctx)
	}
	if err != nil {
		return nil, err
	}
	server, err := login.Server(options.check)
	if err != nil {
		return nil, err
	}
	source := "none"
	username := ""
	if savedURL, err := gramps.NormalizeURL(login.URL); err == nil && savedURL == server {
		username = login.Username
		if login.HasTokens() {
			source = "saved session"
		}
	}
	path := login.Path
	switch external, err := connection.Source(); {
	case err != nil:
		return nil, err
	case external.Name != "":
		source, username, path = external.Name, external.Username, cmp.Or(external.Path, path)
	}
	result := &authStatus{Account: login.Account, URL: server, Username: username, Credentials: source, Session: "missing", Config: path}
	if source != "none" {
		result.Session = "configured"
	}
	if source == "saved session" {
		result.Tree = &login.Tree
	}
	if options.check {
		client, err := a.client(ctx, true)
		if err != nil {
			return nil, err
		}
		user, err := endpoint.CurrentUser(ctx, client)
		if err != nil {
			return nil, fmt.Errorf("session check failed: %w", err)
		}
		result.sessionUser = &sessionUser{ServerUser: user.Str("name"), Role: roleName(user.Str("role"))}
	}
	return result, nil
}

const authLogoutExample = "  grmps auth logout"

func (a *app) authLogoutCommand() *cobra.Command {
	return &cobra.Command{
		Use:     "logout",
		Short:   "Delete the saved session (server tokens stay valid until they expire)",
		Example: authLogoutExample,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.runLogout(cmd.Context(), a.diagnosticWriter(cmd))
		},
	}
}

func (a *app) runLogout(ctx context.Context, diagnostics io.Writer) error {
	login, err := connect.Open(a.connection(a.timeout))
	if err != nil {
		return err
	}
	release, err := login.Lock(ctx)
	if err != nil {
		return err
	}
	defer release()
	if err := login.Remove(); err != nil {
		return err
	}
	// Removing the session already completed; a failed notice must not ask callers to retry it.
	_, _ = fmt.Fprintln(diagnostics, "Local session removed.")
	return nil
}

// Set the terminal state before starting the cancellable read so cancellation
// cannot race a background reader that disables echo after we restore it.
func readTerminalPassword(ctx context.Context, input *os.File) (password []byte, err error) {
	fd := int(input.Fd())
	state, err := term.MakeRaw(fd)
	if err != nil {
		return nil, err
	}
	var once sync.Once
	var restoreErr error
	restore := func() error {
		once.Do(func() { restoreErr = term.Restore(fd, state) })
		return restoreErr
	}
	defer func() { err = errors.Join(err, restore()) }()
	reader := terminalPasswordInput{File: input, ctx: ctx, restore: restore}
	return readContextInput(ctx, reader, func(reader io.Reader) ([]byte, error) {
		terminal := term.NewTerminal(struct {
			io.Reader
			io.Writer
		}{reader, io.Discard}, "")
		line, err := terminal.ReadPassword("")
		return []byte(line), err
	})
}

type terminalPasswordInput struct {
	*os.File
	ctx     context.Context
	restore func() error
}

func (input terminalPasswordInput) Read(data []byte) (int, error) {
	n, err := input.File.Read(data)
	if cause := input.ctx.Err(); cause != nil {
		return 0, cause
	}
	if bytes.IndexByte(data[:n], 3) >= 0 { // Raw terminal input delivers Ctrl-C as a byte.
		return 0, context.Canceled
	}
	return n, err
}

func (input terminalPasswordInput) Close() error {
	return errors.Join(input.restore(), input.File.Close())
}

// Gramps Web user roles from least to most privileged; each role's ID is its
// index minus two.
var roles = []string{"unconfirmed", "disabled", "guest", "member", "contributor", "editor", "owner", "admin"}

func roleName(code string) string {
	for i, name := range roles {
		if code == strconv.Itoa(i-2) {
			return name
		}
	}
	return "role " + code
}

// roleID returns the ID of a role given to flag by ID or by name, ignoring
// case. IDs pass unchanged: administration writes check their range (see the
// administration server gap) and a list filter outside it matches nobody.
func roleID(flag, text string) (string, error) {
	for i, name := range roles {
		if strings.EqualFold(text, name) {
			return strconv.Itoa(i - 2), nil
		}
	}
	if _, err := strconv.Atoi(text); err != nil {
		return "", fault.InvalidInput(fmt.Errorf("--%s takes a role ID or one of %s", flag, strings.Join(roles, ", ")))
	}
	return text, nil
}
