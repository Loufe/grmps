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
// (api/resources/token.py:181-239).
type signIn struct {
	users map[string]string
	// refresh maps each issued refresh token to the refusal it now gets; the
	// zero refusal accepts it.
	refresh map[string]refusal
	access  []string
	issued  int
}

// refusal is the status and message a refresh token is refused with.
type refusal struct {
	status  int
	message string
}

// publicRoute reports a request the fake serves without an access token.
func publicRoute(r *http.Request) bool {
	switch r.Method {
	case http.MethodGet:
		return r.URL.Path == "/api/openapi.json" || r.URL.Path == "/api/oidc/config/" || r.URL.Path == "/api/anniversaries.ics"
	case http.MethodPost:
		return r.URL.Path == "/api/token/" || r.URL.Path == "/api/token/refresh/"
	default:
		return false
	}
}

// AddUser lets username sign in with password.
func (s *Server) AddUser(username, password string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.signIn.users == nil {
		s.signIn.users, s.signIn.refresh = map[string]string{}, map[string]refusal{}
	}
	s.signIn.users[username] = password
}

// ExpireTokens expires every access and refresh token the fake issued, as
// their JWT expiry would; Token stays valid.
func (s *Server) ExpireTokens() {
	s.refuseTokens(refusal{http.StatusUnauthorized, "Token has expired"})
}

// RevokeTokens revokes every refresh token the fake issued, as a password
// change does (api/resources/token.py:135-137), and expires its access tokens
// so that the next request refreshes; Token stays valid.
func (s *Server) RevokeTokens() {
	s.refuseTokens(refusal{http.StatusForbidden, "Token has been revoked"})
}

func (s *Server) refuseTokens(refused refusal) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokens = slices.DeleteFunc(s.tokens, func(token string) bool { return slices.Contains(s.signIn.access, token) })
	for token := range s.signIn.refresh {
		s.signIn.refresh[token] = refused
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
// pinned server does (api/resources/token.py:203-206).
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
	s.signIn.refresh[refresh] = refusal{}
	s.encode(w, resource.Object{"access_token": s.issueAccess(), "refresh_token": refresh})
}

// refreshAccess answers a refresh as flask-jwt-extended does, 422 for a token
// it cannot verify, or with the refusal the token was given.
func (s *Server) refreshAccess(w http.ResponseWriter, r *http.Request, _ []byte) {
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	switch refused, issued := s.signIn.refresh[token]; {
	case !issued:
		s.respond(w, http.StatusUnprocessableEntity, resource.Object{"message": "Not enough segments"})
	case refused.status != 0:
		s.respond(w, refused.status, resource.Object{"message": refused.message})
	default:
		s.encode(w, resource.Object{"access_token": s.issueAccess()})
	}
}
