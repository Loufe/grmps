// Package endpoint wraps native Gramps Web endpoints beyond record reads:
// server metadata and administration, sessions, capabilities and API
// coverage, exports and reports, OCR, face detection, DNA, sync, calendar
// tokens, anniversaries, native calculations and timelines, bookmarks, name
// settings, transaction history and raw operation classification.
package endpoint

import (
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/resource"
)

// API operation coverage classes.
const (
	// CoverageCommand: a typed command exposes the operation.
	CoverageCommand = "command"
	// CoverageWorkflow: typed commands call it internally, without a command of its own.
	CoverageWorkflow = "workflow"
	// CoverageRaw: available only through grmps api.
	CoverageRaw = "raw"
	// CoverageRefused: grmps api refuses it; typed commands replace it.
	CoverageRefused = "refused"
	// CoverageServer: browser, e-mail or server-side flows the CLI never calls.
	CoverageServer = "server"
)

// APIOperation classifies one pinned method and path. Use names the command
// for command and workflow operations, and gives the reason otherwise.
type APIOperation struct {
	Method   string `json:"method"`
	Path     string `json:"path"`
	Coverage string `json:"coverage"`
	Use      string `json:"use"`
}

// recordOperations classifies the shared record endpoints. Tags have no merge.
func recordOperations() []APIOperation {
	var operations []APIOperation
	for _, kind := range resource.Types {
		name, path := kind.Name, "/api/"+kind.Name+"/"
		create := name + " create"
		if name == "media" {
			create = "media upload"
		}
		operations = append(operations,
			APIOperation{"GET", path, CoverageCommand, name + " list"},
			APIOperation{"POST", path, CoverageCommand, create},
			APIOperation{"POST", path + "query/", CoverageCommand, name + " query"},
			APIOperation{"GET", path + "{handle}", CoverageCommand, name + " get"},
			APIOperation{"PUT", path + "{handle}", CoverageCommand, name + " edit"},
			APIOperation{"DELETE", path + "{handle}", CoverageCommand, name + " delete"})
		if name != "tags" {
			operations = append(operations, APIOperation{"POST", path + "{phoenix_handle}/merge/{titanic_handle}", CoverageCommand, name + " merge"})
		}
	}
	return operations
}

// APICoverage lists every operation of the pinned OpenAPI document. A unit
// test fails when a pinned operation is unclassified or a classified one no
// longer exists. Advertised operations do not prove write correctness; the
// native contract suite verifies typed writes against the pinned server.
var APICoverage = append(recordOperations(), []APIOperation{
	{"POST", "/api/objects/", CoverageWorkflow, "reconcile apply"},
	{"POST", "/api/objects/delete/", CoverageRefused, "bulk native deletion; TYPE delete reviews each record"},
	{"POST", "/api/objects/delete-by-handle/", CoverageRefused, "bulk native deletion; TYPE delete reviews each record"},
	{"POST", "/api/objects/edit-by-handle/", CoverageRefused, "bulk native tag and privacy edits; TYPE edit reviews each record"},
	{"POST", "/api/transactions/", CoverageWorkflow, "sync apply"},
	{"GET", "/api/transactions/history/", CoverageCommand, "history list"},
	{"GET", "/api/transactions/history/{transaction_id}", CoverageCommand, "history get"},
	{"GET", "/api/transactions/history/{transaction_id}/undo", CoverageWorkflow, "history undo"},
	{"POST", "/api/transactions/history/{transaction_id}/undo", CoverageCommand, "history undo"},
	{"GET", "/api/transactions/history/objects/{obj_class}/{obj_handle}", CoverageCommand, "history object"},
	{"POST", "/api/token/", CoverageCommand, "auth login"},
	{"POST", "/api/token/refresh/", CoverageWorkflow, "status"},
	{"POST", "/api/token/sync/", CoverageWorkflow, "status"},
	{"GET", "/api/token/create_owner/", CoverageRaw, "first-run owner setup"},
	{"POST", "/api/token/create_owner/", CoverageRaw, "first-run owner setup"},
	{"GET", "/api/oidc/login/", CoverageCommand, "auth oidc login"},
	{"GET", "/api/oidc/callback/", CoverageServer, "browser OIDC redirect target"},
	{"GET", "/api/oidc/callback/{provider_id}", CoverageServer, "browser OIDC redirect target"},
	{"GET", "/api/oidc/config/", CoverageCommand, "auth oidc providers"},
	{"POST", "/api/oidc/tokens/", CoverageCommand, "auth oidc exchange"},
	{"GET", "/api/oidc/logout/", CoverageServer, "browser OIDC logout redirect"},
	{"POST", "/api/oidc/link/", CoverageServer, "browser OIDC account linking"},
	{"POST", "/api/oidc/link/complete/", CoverageServer, "browser OIDC account linking"},
	{"GET", "/api/people/{handle}/timeline", CoverageCommand, "people timeline"},
	{"GET", "/api/people/{handle}/dna/matches", CoverageCommand, "dna matches"},
	{"GET", "/api/people/{handle}/ydna", CoverageCommand, "dna ydna"},
	{"GET", "/api/families/{handle}/timeline", CoverageCommand, "families timeline"},
	{"GET", "/api/events/{handle1}/span/{handle2}", CoverageCommand, "events span"},
	{"GET", "/api/timelines/people/", CoverageRaw, "multi-person timeline"},
	{"GET", "/api/timelines/families/", CoverageRaw, "multi-family timeline"},
	{"GET", "/api/places/coordinates/", CoverageRaw, "place coordinate listing; maps places reads records"},
	{"GET", "/api/trees/{tree_id}", CoverageCommand, "tree get"},
	{"PUT", "/api/trees/{tree_id}", CoverageCommand, "tree edit"},
	{"GET", "/api/trees/", CoverageCommand, "tree list"},
	{"POST", "/api/trees/", CoverageCommand, "tree create"},
	{"POST", "/api/trees/{tree_id}/disable", CoverageCommand, "tree disable"},
	{"POST", "/api/trees/{tree_id}/enable", CoverageCommand, "tree enable"},
	{"POST", "/api/trees/{tree_id}/repair", CoverageCommand, "tree repair"},
	{"POST", "/api/trees/{tree_id}/migrate", CoverageCommand, "tree migrate"},
	{"GET", "/api/trees/{tree_id}/config", CoverageCommand, "tree settings get"},
	{"PUT", "/api/trees/{tree_id}/config", CoverageCommand, "tree settings edit"},
	{"POST", "/api/trees/{tree_id}/verify", CoverageCommand, "tree verify"},
	{"GET", "/api/types/custom/{datatype}", CoverageCommand, "types list"},
	{"GET", "/api/types/custom/", CoverageCommand, "types list"},
	{"GET", "/api/types/default/{datatype}/map", CoverageCommand, "types map"},
	{"GET", "/api/types/default/{datatype}", CoverageCommand, "types list"},
	{"GET", "/api/types/default/", CoverageCommand, "types list"},
	{"GET", "/api/types/", CoverageRaw, "type catalog index"},
	{"GET", "/api/name-formats/", CoverageCommand, "names formats list"},
	{"GET", "/api/name-groups/{surname}/{group}", CoverageRaw, "names groups get reads the surname mapping"},
	{"POST", "/api/name-groups/{surname}/{group}", CoverageCommand, "names groups set"},
	{"GET", "/api/name-groups/{surname}", CoverageCommand, "names groups get"},
	{"POST", "/api/name-groups/{surname}", CoverageRaw, "names groups reset maps a surname to itself instead"},
	{"GET", "/api/name-groups/", CoverageCommand, "names groups list"},
	{"POST", "/api/name-groups/", CoverageRaw, "bulk surname mapping replacement"},
	{"GET", "/api/bookmarks/{namespace}", CoverageRaw, "bookmarks list reads every namespace"},
	{"GET", "/api/bookmarks/", CoverageCommand, "bookmarks list"},
	{"PUT", "/api/bookmarks/{namespace}/{handle}", CoverageCommand, "bookmarks add"},
	{"DELETE", "/api/bookmarks/{namespace}/{handle}", CoverageCommand, "bookmarks delete"},
	{"GET", "/api/filters/{namespace}/{name}", CoverageCommand, "filters get"},
	{"DELETE", "/api/filters/{namespace}/{name}", CoverageCommand, "filters delete"},
	{"GET", "/api/filters/{namespace}", CoverageCommand, "filters rules"},
	{"POST", "/api/filters/{namespace}", CoverageCommand, "filters create"},
	{"PUT", "/api/filters/{namespace}", CoverageCommand, "filters edit"},
	{"GET", "/api/filters/", CoverageCommand, "filters list"},
	{"GET", "/api/translations/{language}", CoverageRaw, "user-interface translations"},
	{"POST", "/api/translations/{language}", CoverageRaw, "user-interface translations"},
	{"GET", "/api/translations/", CoverageRaw, "user-interface translations"},
	{"POST", "/api/parsers/dna-match", CoverageCommand, "dna parse"},
	{"GET", "/api/relations/{handle1}/{handle2}", CoverageCommand, "people kinship"},
	{"GET", "/api/relations/{handle1}/{handle2}/all", CoverageCommand, "people kinship"},
	{"GET", "/api/relations/{handle1}/{handle2}/paths", CoverageRaw, "chains of family links; people relationship walks recorded links itself"},
	{"GET", "/api/living/{handle}/dates", CoverageCommand, "people estimated-dates"},
	{"GET", "/api/living/{handle}", CoverageCommand, "people living"},
	{"GET", "/api/reports/{report_id}/file", CoverageRaw, "synchronous report download; report generate uses the job route"},
	{"POST", "/api/reports/{report_id}/file", CoverageCommand, "report generate"},
	{"GET", "/api/reports/{report_id}", CoverageCommand, "report options"},
	{"GET", "/api/reports/", CoverageCommand, "report list"},
	{"GET", "/api/reports/{report_id}/file/processed/{filename}", CoverageWorkflow, "server-job download"},
	{"GET", "/api/facts/", CoverageCommand, "statistics"},
	{"GET", "/api/exporters/{extension}/file", CoverageWorkflow, "backup"},
	{"POST", "/api/exporters/{extension}/file", CoverageCommand, "export generate"},
	{"GET", "/api/exporters/{extension}/file/processed/{filename}", CoverageWorkflow, "server-job download"},
	{"GET", "/api/exporters/{extension}", CoverageCommand, "export options"},
	{"GET", "/api/exporters/", CoverageCommand, "export list"},
	{"POST", "/api/importers/{extension}/file", CoverageCommand, "import file"},
	{"POST", "/api/importers/{extension}/file/restore", CoverageCommand, "tree restore"},
	{"GET", "/api/importers/{extension}", CoverageRaw, "single importer description; import formats lists all"},
	{"GET", "/api/importers/", CoverageCommand, "import formats"},
	{"GET", "/api/backups/", CoverageRaw, "stored server backups"},
	{"POST", "/api/backups/", CoverageRaw, "stored server backups"},
	{"GET", "/api/backups/{backup_id}", CoverageRaw, "stored server backups"},
	{"DELETE", "/api/backups/{backup_id}", CoverageRaw, "stored server backups"},
	{"POST", "/api/backups/{backup_id}/restore", CoverageRefused, "backup restore server job; tree restore reviews, fences and verifies a restore"},
	{"POST", "/api/backups/restore", CoverageRefused, "backup restore server job; tree restore reviews, fences and verifies a restore"},
	{"GET", "/api/holidays/{country}/{year}/{month}/{day}", CoverageRaw, "holiday calendar"},
	{"GET", "/api/holidays/", CoverageRaw, "holiday calendar"},
	{"GET", "/api/metadata/", CoverageCommand, "status"},
	{"GET", "/api/metadata/researcher/", CoverageCommand, "researcher get"},
	{"PUT", "/api/metadata/researcher/", CoverageCommand, "researcher edit"},
	{"GET", "/api/metadata/server/", CoverageRaw, "server capabilities without tree details"},
	{"GET", "/api/anniversaries.ics", CoverageCommand, "anniversaries export"},
	{"GET", "/api/users/", CoverageCommand, "users list"},
	{"POST", "/api/users/", CoverageRaw, "bulk user creation"},
	{"GET", "/api/users/{user_name}/", CoverageCommand, "users get"},
	{"POST", "/api/users/{user_name}/", CoverageCommand, "users create"},
	{"PUT", "/api/users/{user_name}/", CoverageCommand, "users edit"},
	{"DELETE", "/api/users/{user_name}/", CoverageCommand, "users delete"},
	{"GET", "/api/users/-/access-tokens/{scope}/", CoverageCommand, "anniversaries token status"},
	{"POST", "/api/users/-/access-tokens/{scope}/", CoverageCommand, "anniversaries token create"},
	{"DELETE", "/api/users/-/access-tokens/{scope}/", CoverageCommand, "anniversaries token revoke"},
	{"GET", "/api/users/-/access-tokens/{scope}/tokens/", CoverageCommand, "auth sync-token list"},
	{"POST", "/api/users/-/access-tokens/{scope}/tokens/", CoverageCommand, "auth sync-token create"},
	{"DELETE", "/api/users/-/access-tokens/{scope}/tokens/{token_id}/", CoverageCommand, "auth sync-token revoke"},
	{"POST", "/api/users/{user_name}/register/", CoverageRaw, "self-registration"},
	{"GET", "/api/register/config/", CoverageRaw, "self-registration"},
	{"POST", "/api/users/{user_name}/merge/", CoverageRaw, "user account merge"},
	{"GET", "/api/users/-/oidc-accounts/", CoverageRaw, "linked OIDC accounts"},
	{"DELETE", "/api/users/-/oidc-accounts/{account_id}/", CoverageRaw, "linked OIDC accounts"},
	{"GET", "/api/users/-/push-subscriptions/", CoverageServer, "browser Web Push subscriptions"},
	{"POST", "/api/users/-/push-subscriptions/", CoverageServer, "browser Web Push subscriptions"},
	{"DELETE", "/api/users/-/push-subscriptions/", CoverageServer, "browser Web Push subscriptions"},
	{"POST", "/api/users/{user_name}/create_owner/", CoverageRaw, "first-run owner setup"},
	{"GET", "/api/users/-/email/confirm/", CoverageServer, "e-mail confirmation link"},
	{"POST", "/api/users/{user_name}/password/change", CoverageRaw, "password change"},
	{"GET", "/api/users/-/password/reset/", CoverageServer, "e-mailed password reset form"},
	{"POST", "/api/users/-/password/reset/", CoverageServer, "e-mailed password reset form"},
	{"POST", "/api/users/{user_name}/password/reset/trigger/", CoverageRaw, "password reset e-mail"},
	{"GET", "/api/search/", CoverageCommand, "search"},
	{"POST", "/api/search/index/", CoverageCommand, "search-index rebuild"},
	{"POST", "/api/chat/", CoverageRaw, "AI chat assistant"},
	{"GET", "/api/config/", CoverageCommand, "server-settings list"},
	{"GET", "/api/config/{key}/", CoverageCommand, "server-settings get"},
	{"PUT", "/api/config/{key}/", CoverageCommand, "server-settings set"},
	{"DELETE", "/api/config/{key}/", CoverageCommand, "server-settings delete"},
	{"GET", "/api/tasks/", CoverageCommand, "server-job list"},
	{"GET", "/api/tasks/{task_id}", CoverageCommand, "server-job get"},
	{"GET", "/api/media/{handle}/file", CoverageCommand, "media download"},
	{"PUT", "/api/media/{handle}/file", CoverageCommand, "media replace"},
	{"GET", "/api/media/{handle}/face_detection", CoverageCommand, "media faces detect"},
	{"POST", "/api/media/{handle}/ocr", CoverageCommand, "media ocr run"},
	{"POST", "/api/media/archive/", CoverageWorkflow, "backup"},
	{"GET", "/api/media/archive/{filename}", CoverageWorkflow, "backup"},
	{"POST", "/api/media/archive/upload/zip", CoverageCommand, "media import-archive"},
	{"GET", "/api/media/{handle}/tile/{z}/{x}/{y}", CoverageCommand, "media tile"},
	{"GET", "/api/media/{handle}/thumbnail/{size}", CoverageCommand, "media thumbnail"},
	{"GET", "/api/media/{handle}/cropped/{x1}/{y1}/{x2}/{y2}", CoverageCommand, "media crop"},
	{"GET", "/api/media/{handle}/cropped/{x1}/{y1}/{x2}/{y2}/thumbnail/{size}", CoverageCommand, "media crop"},
}...)

// findAPIOperation returns the classification of "METHOD PATH".
func findAPIOperation(operation string) (APIOperation, bool) {
	method, path, _ := strings.Cut(operation, " ")
	index := slices.IndexFunc(APICoverage, func(o APIOperation) bool { return o.Method == method && o.Path == path })
	if index < 0 {
		return APIOperation{}, false
	}
	return APICoverage[index], true
}
