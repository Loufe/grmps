package grampsfake

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

// signIn holds the users the fake signs in and the tokens it issued them.
// Like the pinned server, POST token/ trades a username and password for an
// access and refresh token pair and POST token/refresh/ trades a refresh
// token, sent as the bearer token, for a new access token
// (api/resources/token.py:167-225).
type signIn struct {
	users map[string]string
	// refresh maps each issued refresh token to whether it is still valid.
	refresh map[string]bool
	access  []string
	issued  int
}

// publicRoute reports a request the fake serves without an access token.
func publicRoute(r *http.Request) bool {
	return r.Method == http.MethodPost && (r.URL.Path == "/api/token/" || r.URL.Path == "/api/token/refresh/")
}

// AddUser lets username sign in with password.
func (s *Server) AddUser(username, password string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.signIn.users == nil {
		s.signIn.users, s.signIn.refresh = map[string]string{}, map[string]bool{}
	}
	s.signIn.users[username] = password
}

// ExpireTokens expires every access and refresh token the fake issued, as
// their JWT expiry would; Token stays valid.
func (s *Server) ExpireTokens() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokens = slices.DeleteFunc(s.tokens, func(token string) bool { return slices.Contains(s.signIn.access, token) })
	for token := range s.signIn.refresh {
		s.signIn.refresh[token] = false
	}
}

// issueAccess returns a new access token claiming the fake tree and accepts
// it; the caller holds the lock.
func (s *Server) issueAccess() string {
	s.signIn.issued++
	claims := base64.RawURLEncoding.EncodeToString(fmt.Appendf(nil, `{"tree":"fake-tree","jti":"%d"}`, s.signIn.issued))
	token := "fake-header." + claims + ".fake-signature"
	s.signIn.access = append(s.signIn.access, token)
	s.tokens = append(s.tokens, token)
	return token
}

// login answers a sign-in: 403 for credentials it does not hold, as the
// pinned server does (api/resources/token.py:192-195).
func (s *Server) login(w http.ResponseWriter, _ *http.Request, body []byte) {
	var credentials struct{ Username, Password string }
	if jsoninput.Decode(body, &credentials) != nil || credentials.Username == "" || credentials.Password == "" {
		s.failure(w, http.StatusUnprocessableEntity, "username and password are required")
		return
	}
	if password, ok := s.signIn.users[credentials.Username]; !ok || password != credentials.Password {
		s.respond(w, http.StatusForbidden, resource.Object{"error": map[string]any{"code": http.StatusForbidden, "message": "Invalid username or password", "type": "invalid_credentials"}})
		return
	}
	refresh := fmt.Sprintf("fake-refresh-%d", s.signIn.issued)
	s.signIn.refresh[refresh] = true
	s.encode(w, resource.Object{"access_token": s.issueAccess(), "refresh_token": refresh})
}

// refreshAccess answers a refresh as flask-jwt-extended does: 401 for an
// expired refresh token and 422 for one it cannot verify.
func (s *Server) refreshAccess(w http.ResponseWriter, r *http.Request, _ []byte) {
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	switch valid, issued := s.signIn.refresh[token]; {
	case !issued:
		s.respond(w, http.StatusUnprocessableEntity, resource.Object{"message": "Not enough segments"})
	case !valid:
		s.respond(w, http.StatusUnauthorized, resource.Object{"message": "Token has expired"})
	default:
		s.encode(w, resource.Object{"access_token": s.issueAccess()})
	}
}
