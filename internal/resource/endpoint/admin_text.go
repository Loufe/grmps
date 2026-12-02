package endpoint

import (
	"cmp"

	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
)

type adminRecords struct {
	resource.Listing[resource.Object]
	kind string
}

func (r adminRecords) RenderText(p *output.Layout) {
	if r.kind == "user" {
		r.Table(p, "Users", "", []string{"Username", "Name", "Role", "Tree"}, func(user resource.Object) []string {
			return []string{user.Str("name"), user.Str("full_name"), RoleName(user.Str("role")), user.Str("tree")}
		})
	} else {
		r.Table(p, "Trees", "", []string{"ID", "Name"}, func(tree resource.Object) []string {
			return []string{cmp.Or(tree.Str("id"), tree.Str("tree_id")), tree.Str("name")}
		})
	}
}
