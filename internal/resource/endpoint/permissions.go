package endpoint

import (
	"fmt"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/resource"
)

// OperationPermissions maps each native operation to the token permissions it needs.
var OperationPermissions = map[string][]string{
	"tree_create":         {"AddTree"},
	"tree_edit_own":       {"EditTree"},
	"tree_edit_other":     {"EditOtherTree"},
	"tree_quota":          {"EditTreeQuota"},
	"tree_min_role_ai":    {"EditTreeMinRoleAI"},
	"tree_enable_disable": {"DisableTree"},
	"tree_repair":         {"RepairTree"},
	"tree_schema_upgrade": {"UpgradeSchema"},
	"users_create":        {"AddUser"},
	"users_view":          {"ViewOtherUser"},
	"users_edit":          {"EditOtherUser"},
	"users_delete":        {"DeleteUser"},
	"users_assign_tree":   {"EditUserTree"},
	"users_edit_role":     {"EditUserRole"},
	"users_make_admin":    {"MakeAdmin"},
	"configuration_view":  {"ViewSettings"},
	"configuration_edit":  {"EditSettings"},
	"native_import":       {"ImportFile", "ViewPrivate"},
	"native_restore":      {"ImportFile", "ViewPrivate", "BatchDeleteObjects"},
	"native_sync":         {"AddObject", "EditObject", "DeleteObject", "ViewPrivate"},
}

// Identity is the active account on the configured server with its token's
// permissions and tree. Saved receipts and review hashes encode it; the fields
// keep the sorted key order of its original object encoding.
type Identity struct {
	Permissions []string        `json:"permissions"`
	Server      string          `json:"server"`
	Tree        string          `json:"tree"`
	User        resource.Object `json:"user"`
}

// UserName returns the account name.
func (identity Identity) UserName() string { return identity.User.Str("name") }

// Has reports whether the token holds every permission.
func (identity Identity) Has(permissions ...string) bool {
	for _, p := range permissions {
		if !slices.Contains(identity.Permissions, p) {
			return false
		}
	}
	return true
}

// Require refuses an operation the token does not permit, naming the missing
// permissions, and refuses an operation it does not know.
func (identity Identity) Require(operation string) error {
	needed, known := OperationPermissions[operation]
	if !known {
		return fmt.Errorf("unknown native operation %q", operation)
	}
	var missing []string
	for _, p := range needed {
		if !identity.Has(p) {
			missing = append(missing, p)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	return &gramps.PermissionError{Message: fmt.Sprintf("%s requires native %s permission; check this account's role and token scope", strings.ReplaceAll(operation, "_", " "), strings.Join(missing, ", "))}
}
