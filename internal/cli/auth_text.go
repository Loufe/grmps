package cli

import (
	"io"
	"strings"

	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
)

func (s authStatus) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Fields(output.Field("Account", s.Account), output.Field("Username", s.Username),
		output.Field("Server", s.URL), output.Field("Session", s.Session), output.Field("Credentials", s.Credentials),
		output.Field("Session file", s.Config))
	if s.Tree != nil && *s.Tree != "" {
		p.Fields(output.Field("Tree", *s.Tree))
	}
	if s.sessionUser != nil {
		role := s.Role
		if strings.HasPrefix(role, "role ") {
			role = "unknown"
		}
		p.Fields(output.Field("Server user", s.ServerUser), output.Field("Role", role))
	}
	return p.Err()
}

func (s savedTree) renderText(p *output.Layout) {
	p.Fields(output.Field("Tree", s.Tree), output.Field("Verified", s.Verified), output.Field("Session file", s.Config))
}

func (s savedTree) WriteText(w io.Writer) error {
	p := output.NewText(w)
	s.renderText(p)
	return p.Err()
}

func (s savedLogin) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Fields(output.Field("Account", s.Account), output.Field("Username", s.Username), output.Field("Server", s.URL))
	s.renderText(p)
	return p.Err()
}

func (o oidcLogin) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Fields(output.Field("Browser login URL", o.LoginURL), output.Field("Next", o.Next))
	return p.Err()
}

func (o oidcProviders) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Fields(output.Field("Single sign-on enabled", o.Config["enabled"]))
	providers := resource.List(o.Config["providers"])
	p.Section("Providers", len(providers), func(p *output.Layout) {
		for _, provider := range providers {
			p.Line(provider.Str("id"), provider.Str("name"))
		}
	})
	p.Line(o.Config.Str("cli_setup"))
	return p.Err()
}
