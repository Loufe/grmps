package cli

import (
	"context"
	"io"
	"net/url"
	"strconv"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/spf13/cobra"
)

func (a *app) serverStatus(cmd *cobra.Command, query url.Values) error {
	return a.runRead(cmd, func(ctx context.Context, client *gramps.Client) (output.Text, error) {
		status, err := endpoint.ReadServerStatus(ctx, client, query)
		return output.NativeDocument{Data: status.Body, View: status}, err
	})
}

func (f filterList) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line(f.Namespace)
	p.Section("Saved filters", len(f.Filters), func(p *output.Layout) {
		rows := make([][]string, 0, len(f.Filters))
		for _, filter := range f.Filters {
			rows = append(rows, []string{output.ServerValue("name", filter.Name), output.ServerValue("comment", filter.Comment),
				output.ServerValue("function", filter.Function), output.ServerValue("invert", filter.Invert), strconv.Itoa(filter.RuleCount)})
		}
		p.Table([]string{"Name", "Description", "Match", "Invert", "Rules"}, rows)
	})
	return p.Err()
}

func (f filterNamespaces) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Section("Namespaces", len(f.Namespaces), func(p *output.Layout) {
		for _, filters := range f.Namespaces {
			p.Document(filters)
		}
	})
	return p.Err()
}

func (f filterRules) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line(f.Namespace)
	rules := resource.List(f.Rules)
	p.Section("Rules", len(rules), func(p *output.Layout) {
		for _, rule := range rules {
			p.Line(rule.Str("rule"), rule.Str("name"), rule.Str("description"))
			if labels, ok := rule["labels"].([]any); ok && len(labels) > 0 {
				p.Indent(func(p *output.Layout) {
					for _, label := range labels {
						if name, ok := label.(string); ok {
							p.Line(name)
						}
					}
				})
			}
		}
	})
	return p.Err()
}
