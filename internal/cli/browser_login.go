package cli

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"html/template"
	"mime"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Loufe/grmps/internal/atomicfile"
	"github.com/Loufe/grmps/internal/connect"
	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/fileinput"
)

// browserSetup keeps one pending sign-in link per MCP server. Its lifetime is
// independent of the tool call, which returns before the user opens the link.
type browserSetup struct {
	options    connect.Options
	folderFile string
	mu         sync.Mutex
	url        string
	done       <-chan struct{}
}

func (a *app) mcpBrowserSetup() (*browserSetup, error) {
	options := a.connection(a.timeout)
	options.Diagnostics = nil
	login, err := connect.Open(options)
	if err != nil {
		return nil, err
	}
	if login.Account == "" {
		return nil, fault.InvalidInput(errors.New("browser setup requires a named session in GRAMPS_ACCOUNT"))
	}
	return &browserSetup{options: options, folderFile: login.Path + ".folder"}, nil
}

const browserFolderLabel = "Folder for files"

func (b *browserSetup) savedFolder(ctx context.Context) (string, error) {
	data, err := fileinput.Read(ctx, b.folderFile, 16<<10)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read the saved folder: %w", err)
	}
	return string(data), nil
}

// Read the saved setting for each tool call so a new choice or revocation
// takes effect on active connections. A moved folder grants no new access.
func (b *browserSetup) currentFolder(ctx context.Context) (string, error) {
	named, err := b.savedFolder(ctx)
	if err != nil {
		return "", err
	}
	folder, err := checkToolFolder(b.options, named, browserFolderLabel)
	if err != nil {
		return "", err
	}
	if folder != named {
		return "", errors.New("the saved path now resolves to a different folder")
	}
	return folder, nil
}

func (b *browserSetup) open(ctx context.Context) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if b.url != "" {
		select {
		case <-b.done:
		default:
			return b.url, nil
		}
	}

	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	attempt, finish := context.WithTimeout(ctx, 10*time.Minute)
	page := &browserSignIn{
		host: listener.Addr().String(), path: "/" + rand.Text(),
		setup: b, finish: finish,
	}
	server := &http.Server{
		Handler:           page,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		IdleTimeout:       15 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return attempt },
	}
	go func() {
		defer finish()
		_ = server.Serve(listener)
	}()
	context.AfterFunc(attempt, func() {
		shutdown, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if server.Shutdown(shutdown) != nil {
			_ = server.Close()
		}
	})
	b.url, b.done = "http://"+page.host+page.path, attempt.Done()
	return b.url, nil
}

type browserSignIn struct {
	host, path string
	setup      *browserSetup
	finish     context.CancelFunc
	mu         sync.Mutex
	connected  bool
}

func (b *browserSignIn) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Host != b.host || r.URL.Path != b.path {
		http.NotFound(w, r)
		return
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		folder, err := b.setup.savedFolder(r.Context())
		view := browserSignInView{Folder: folder}
		if err != nil {
			view.Error = err.Error()
		}
		renderBrowserSignIn(w, http.StatusOK, view)
	case http.MethodPost:
		b.submit(w, r)
	default:
		w.Header().Set("Allow", "GET, HEAD, POST")
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

func (b *browserSignIn) submit(w http.ResponseWriter, r *http.Request) {
	// A real browser submits the form to the same origin. The random path
	// limits access to the setup link and the host check rejects rebinding.
	if r.Header.Get("Origin") != "http://"+b.host {
		http.Error(w, "Open the sign-in link in your browser", http.StatusForbidden)
		return
	}
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if mediaType != "application/x-www-form-urlencoded" || r.ParseForm() != nil {
		http.Error(w, "Invalid sign-in form", http.StatusBadRequest)
		return
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.connected || r.Context().Err() != nil {
		http.Error(w, "This sign-in link has closed", http.StatusGone)
		return
	}

	view := browserSignInView{
		Server: strings.TrimSpace(r.PostForm.Get("server")),
		User:   strings.TrimSpace(r.PostForm.Get("username")),
		Folder: strings.TrimSpace(r.PostForm.Get("folder")),
	}
	// The terminal warns before sending a password over plain HTTP; a page
	// cannot warn before the password is typed, so it asks the user to
	// confirm the address it warned about before sending it.
	view.Warning = connect.InsecureLogin(view.Server)
	view.Confirmed = r.PostForm.Get("insecure") == view.Server
	if view.Warning != "" && !view.Confirmed {
		renderBrowserSignIn(w, http.StatusBadRequest, view)
		return
	}
	if err := b.signIn(r.Context(), view, r.PostForm.Get("password")); err != nil {
		view.Error = err.Error()
		renderBrowserSignIn(w, http.StatusBadRequest, view)
		return
	}
	b.connected = true
	defer b.finish()
	renderBrowserSignIn(w, http.StatusOK, browserSignInView{Connected: true, Folder: view.Folder})
}

func (b *browserSignIn) signIn(ctx context.Context, view browserSignInView, password string) error {
	if view.Server == "" || view.User == "" || password == "" {
		return errors.New("a Gramps Web address, username, and password are required")
	}
	options := b.setup.options
	folder, err := checkToolFolder(options, view.Folder, browserFolderLabel)
	if err != nil {
		return err
	}
	options.URL = view.Server
	login, err := connect.Open(options)
	if err != nil {
		return err
	}
	server, err := login.Server(true)
	if err != nil {
		return err
	}
	if err := login.SignIn(ctx, server, view.User, password); err != nil {
		return err
	}
	if err := saveLogin(ctx, login); err != nil {
		return err
	}
	if err := atomicfile.Replace(b.setup.folderFile, atomicfile.Bytes([]byte(folder))); err != nil {
		return fmt.Errorf("save the folder for files: %w", err)
	}
	return nil
}

type browserSignInView struct {
	Server, User, Folder, Error, Warning string
	Connected, Confirmed                 bool
}

func renderBrowserSignIn(w http.ResponseWriter, status int, view browserSignInView) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "same-origin")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	w.WriteHeader(status)
	_ = browserSignInPage.Execute(w, view)
}

var browserSignInPage = template.Must(template.New("sign-in").Parse(`<!doctype html>
<html lang="en">
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Connect to Gramps Web</title>
<style>
  body { color-scheme: light dark; font: 1rem/1.5 system-ui, sans-serif; margin: 3rem auto; padding: 0 1rem; max-width: 27rem; }
  h1 { line-height: 1.2; }
  label { display: block; margin: 1rem 0; }
  input, button { box-sizing: border-box; font: inherit; padding: .55rem .7rem; }
  input { display: block; margin-top: .25rem; width: 100%; }
  [type="checkbox"] { display: inline; width: auto; }
  [role="alert"] { border-inline-start: .25rem solid currentColor; padding-inline-start: .75rem; }
</style>
<main>
<h1>Connect to Gramps Web</h1>
{{if .Connected}}
<p>Connected. Close this tab and return to Codex.</p>
{{if .Folder}}<p>You can now upload files from <strong>{{.Folder}}</strong>.</p>{{end}}
{{else}}
<p>Use your Gramps Web account. For a remote server, use its HTTPS address.</p>
{{if .Error}}<p role="alert">{{.Error}}</p>{{end}}
<form method="post">
<label>Gramps Web address
<input type="url" name="server" value="{{.Server}}" placeholder="https://gramps.example.com" required>
</label>
<label>Username
<input name="username" value="{{.User}}" autocomplete="username" required>
</label>
<label>Password
<input type="password" name="password" autocomplete="current-password" required>
</label>
<label>Folder for files (optional)
<input name="folder" value="{{.Folder}}" placeholder="C:\Users\you\Documents\Gramps files" autocomplete="off" aria-describedby="folder-help">
</label>
<p id="folder-help">Enter the full path of an existing folder for genealogy files. Codex can upload files from this folder and save files there. Leave it blank to disable file access.</p>
{{if .Warning}}<p role="alert">{{.Warning}}</p>
<label><input type="checkbox" name="insecure" value="{{.Server}}"{{if .Confirmed}} checked{{end}}> Send my password over HTTP anyway</label>
{{end}}<button>Sign in</button>
</form>
{{end}}
</main>
</html>
`))
