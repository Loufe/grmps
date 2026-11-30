package endpoint

import (
	"cmp"
	"io"

	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
)

type adminRecords struct {
	resource.Listing[resource.Object]
	kind string
}

func (r adminRecords) WriteText(w io.Writer) error {
	p := output.NewText(w)
	if r.kind == "user" {
		r.RenderText(p, "Users", "", []string{"Username", "Name", "Role", "Tree"}, func(user resource.Object) []string {
			return []string{user.Str("name"), user.Str("full_name"), RoleName(user.Str("role")), user.Str("tree")}
		})
	} else {
		r.RenderText(p, "Trees", "", []string{"ID", "Name"}, func(tree resource.Object) []string {
			return []string{cmp.Or(tree.Str("id"), tree.Str("tree_id")), tree.Str("name")}
		})
	}
	return p.Err()
}
