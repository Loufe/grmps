package endpoint

import (
	"errors"
	"net/url"
	"path"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
)

// RefuseRawOperation rejects routes that bypass the typed write checks:
// hand-composed native transactions, bulk object edits and deletion and native jobs
// that can keep changing the tree after their response. Pass the resolved
// request URL so prefixed API paths are recognized.
func RefuseRawOperation(method string, target *url.URL) error {
	if !strings.EqualFold(method, "POST") || target == nil {
		return nil
	}
	route := apiRoute(target)
	parts := strings.Split(route, "/")
	var message string
	switch {
	case route == "transactions":
		message = "POST transactions/ applies hand-composed native transactions, which bypass review and verification; use grmps sync to exchange reviewed changes, or the typed record commands"
	case route == "objects/delete" || route == "objects/delete-by-handle":
		message = "bulk native deletion bypasses backlink review and verification; use grmps TYPE delete, such as grmps notes delete N1 N2, which reviews and verifies each deletion"
	case route == "objects/edit-by-handle":
		message = "bulk native edits bypass review and verification; use grmps TYPE edit, such as grmps people edit I1 --add tag_list=name:Research, which reviews and verifies each record"
	case len(parts) == 3 && parts[0] == "trees" && (parts[2] == "repair" || parts[2] == "migrate"):
		message = "native tree " + parts[2] + " runs as a server job that can outlast its response; use grmps tree " + parts[2] + ", which fences later writes until the job ends"
	case len(parts) == 4 && parts[0] == "transactions" && parts[1] == "history" && parts[3] == "undo":
		message = "native undo runs as a server job; use grmps history undo ID, which previews the server's check and reports the committed transaction"
	case route == "media/archive/upload/zip":
		message = "native media archive imports run as a server job; use grmps media import-archive, which reviews, fences and verifies the import"
	case len(parts) == 3 && parts[0] == "importers" && parts[2] == "file":
		message = "native imports run as a server job; use grmps import file, which previews with --dry-run, then fences and verifies the import"
	case parts[0] == "backups" && parts[len(parts)-1] == "restore" && len(parts) <= 3:
		message = "native backup restores run as a server job; use grmps tree restore, which accepts only Gramps XML and reviews, fences and verifies the restore"
	case len(parts) == 4 && parts[0] == "importers" && parts[2] == "file" && parts[3] == "restore":
		message = "native restores run as a server job; use grmps tree restore, which accepts only Gramps XML and reviews, fences and verifies the restore"
	default:
		return nil
	}
	return fault.InvalidInput(errors.New(message))
}

// apiRoute returns the cleaned path after the last /api/ without surrounding
// slashes.
func apiRoute(target *url.URL) string {
	route := path.Clean("/" + target.Path)
	if start := strings.LastIndex(route, "/api/"); start >= 0 {
		route = route[start+len("/api/"):]
	}
	return strings.Trim(route, "/")
}
