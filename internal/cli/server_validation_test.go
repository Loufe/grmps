package cli

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

const refusalSecret = "synthetic-private-response"

func nativeRefusalServer(t *testing.T, reads map[string]string, method, path string, status int) (*grampsfake.Server, []string) {
	t.Helper()
	server, base := recordServer(t)
	// ViewPrivate allows complete reviews, with no mutation permissions.
	token := "header." + base64.RawURLEncoding.EncodeToString([]byte(`{"tree":"fake-tree","permissions":["ViewPrivate"]}`)) + ".signature"
	server.AcceptTokens(token)
	setEnv(t, "GRAMPS_TOKEN", token)
	server.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == method && r.URL.Path == path {
			w.WriteHeader(status)
			if status == 422 {
				testcheck.Check(t).Result(fmt.Fprint(w, `{"message":"Validation failed","messages":{"json":{"name":["Not a valid string."]}}}`))
				return
			}
			testcheck.Check(t).Result(fmt.Fprintf(w, `{"message":%q}`, refusalSecret))
		} else if body, ok := reads[r.URL.Path]; ok && r.Method == "GET" {
			if body == "" {
				w.WriteHeader(404)
				return
			}
			testcheck.Check(t).Result(fmt.Fprint(w, body))
		} else if r.URL.Path == "/api/users/-/" {
			testcheck.Check(t).Result(fmt.Fprint(w, `{"name":"Synthetic","tree":"fake-tree"}`))
		} else {
			next(w, r)
		}
	})
	return server, append(base, "--verbose", "--error-format", "json")
}

func TestRecordListRefusalPointsLegacyExpressionsToGOQL(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1"}`)
	server.Override("GET /api/people/{$}", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		for _, key := range []string{"gql", "oql"} {
			if r.URL.Query().Has(key) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnprocessableEntity)
				testcheck.Check(t).Result(fmt.Fprintf(w, `{"messages":{"query":{%q:["Unknown field."]}}}`, key))
				return
			}
		}
		next(w, r)
	})
	for _, key := range []string{"gql", "oql"} {
		_, diagnostic, err := execute(t, "", append(base, "people", "list", "-q", key+"=gramps_id == 'I1'")...)
		assertServerRefusal(t, err, diagnostic, http.StatusUnprocessableEntity, "grmps people query --where-expr")
	}
	if out := executeImport(t, base, "people", "list", "-q", "gramps_id=I1"); out.Str("count") != "1" {
		t.Fatal("a supported list parameter failed", out)
	}
}

func TestReviewedWritesLeaveNativeRefusalsToServer(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, method, path, hint string
		status                   int
		args                     []string
		reads                    map[string]string
	}{
		{"duplicate sync label", "POST", "/api/users/-/access-tokens/sync/tokens/", "use another label", 409,
			[]string{"auth", "sync-token", "create", "--label", "laptop"}, map[string]string{"/api/users/-/access-tokens/sync/tokens/": `[{"id":1,"label":"laptop","created_at":"2026-01-01"}]`}},
		{"missing sync ID", "DELETE", "/api/users/-/access-tokens/sync/tokens/99/", "inspect auth sync-token list", 404,
			[]string{"auth", "sync-token", "revoke", "99"}, map[string]string{"/api/users/-/access-tokens/sync/tokens/": `[]`}},
		{"existing user", "POST", "/api/users/Synthetic/", "use users edit", 409,
			[]string{"users", "create", "Synthetic", "--email", "synthetic@example.invalid", "--full-name", "Synthetic User", "--role", "guest", "--password", "@-"}, map[string]string{"/api/users/Synthetic/": `{"name":"Synthetic","email":"synthetic@example.invalid","full_name":"Synthetic User","role":0,"tree":"fake-tree"}`}},
		{"missing user", "PUT", "/api/users/absent/", "inspect users list", 404,
			[]string{"users", "edit", "absent", "--full-name", "Updated User"}, map[string]string{"/api/users/absent/": ""}},
		{"create own alias", "POST", "/api/users/-/", "users/- supports get and edit", 404,
			[]string{"users", "create", "-", "--email", "synthetic@example.invalid", "--full-name", "Synthetic User", "--role", "guest", "--password", "@-"}, nil},
		{"delete own alias", "DELETE", "/api/users/-/", "users/- supports get and edit", 404, []string{"users", "delete", "-"}, nil},
		{"create tree", "POST", "/api/trees/", "permission denied", 403,
			[]string{"tree", "create", "Synthetic"}, map[string]string{"/api/trees/": `[]`}},
		{"disable tree", "POST", "/api/trees/-/disable", "permission denied", 403,
			[]string{"tree", "disable", "-"}, map[string]string{"/api/trees/-": `{"id":"fake-tree","enabled":true}`}},
		{"tree configuration", "PUT", "/api/trees/-/config", "permission denied", 403,
			[]string{"tree", "settings", "edit", "-", "--input", `{"theme":"dark"}`}, map[string]string{"/api/trees/-/config": `{}`}},
		{"unknown server setting", "PUT", "/api/config/UNSUPPORTED_SETTING/", "inspect server-settings list", 404,
			[]string{"server-settings", "set", "UNSUPPORTED_SETTING", "--value", "example.invalid"}, map[string]string{"/api/config/UNSUPPORTED_SETTING/": ""}},
		{"unknown researcher field", "PUT", "/api/metadata/researcher/", "HTTP 422", 422,
			[]string{"researcher", "edit", "--input", `{"unknown":"value"}`}, map[string]string{"/api/metadata/researcher/": `{}`}},
		{"mistyped researcher field", "PUT", "/api/metadata/researcher/", "HTTP 422", 422,
			[]string{"researcher", "edit", "--input", `{"name":4}`}, map[string]string{"/api/metadata/researcher/": `{}`}},
		{"repair", "POST", "/api/trees/fake-tree/repair", "permission denied", 403,
			[]string{"tree", "repair"}, map[string]string{"/api/trees/-": `{"id":"fake-tree"}`}},
		{"migrate other tree", "POST", "/api/trees/other/migrate", "permission denied", 403,
			[]string{"tree", "migrate", "other"}, map[string]string{"/api/trees/other": `{"id":"other"}`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, base := nativeRefusalServer(t, tc.reads, tc.method, tc.path, tc.status)
			args := append(slices.Clone(base), tc.args...)
			output := filepath.Join(t.TempDir(), "credential.json")
			if slices.Contains(tc.args, "--label") {
				args = append(args, "--output", output)
			}
			out, diag, err := execute(t, "synthetic-password\n", append(slices.Clone(args), "--dry-run")...)
			var preview resource.Object
			if err != nil || jsoninput.Decode([]byte(out), &preview) != nil || len(mutations(server.Requests())) != 0 {
				t.Fatal("review refused locally or dispatched", out, diag, err)
			}
			out, diag, err = execute(t, "synthetic-password\n", append(args, "--expect", preview.Str("review_hash"))...)
			assertServerRefusal(t, err, out+diag, tc.status, tc.hint)
			if writes := mutations(server.Requests()); len(writes) != 1 || writes[0].Method != tc.method || writes[0].Path != tc.path {
				t.Fatal("request did not reach the native endpoint once", writes)
			}
			if _, err := os.Stat(output); !os.IsNotExist(err) {
				t.Fatal("rejected write kept a credential", err)
			}
		})
	}
}

func assertServerRefusal(t *testing.T, err error, output string, status int, hint string) {
	t.Helper()
	var api *gramps.APIError
	if !errors.As(err, &api) || api.StatusCode != status || !strings.Contains(err.Error(), hint) || strings.Contains(output+err.Error(), refusalSecret) {
		t.Fatal("server refusal lost its status, advice or credential redaction", output, err)
	}
}

func TestImporterPermissionsComeFromServerPreview(t *testing.T) {
	t.Parallel()
	for _, action := range []string{"import", "restore"} {
		t.Run(action, func(t *testing.T) {
			path := "/api/importers/gramps/file"
			if action == "restore" {
				path += "/restore"
			}
			server, base := nativeRefusalServer(t, map[string]string{"/api/importers/": `[{"extension":"gramps"}]`}, "POST", path, 403)
			file := filepath.Join(t.TempDir(), "input.gramps")
			testcheck.Require(t).Error(os.WriteFile(file, []byte("synthetic upload"), 0600))
			args := []string{"import", "file", file, "--extension", "gramps"}
			if action == "restore" {
				args = []string{"tree", "restore", file}
			}
			args = append(args, "--target-tree", "fake-tree", "--dry-run")
			out, diag, err := execute(t, "", append(base, args...)...)
			var api *gramps.APIError
			if !errors.As(err, &api) || api.StatusCode != 403 {
				t.Fatal("import permission was refused before the server preview", out, diag, err)
			}
			if writes := mutations(server.Requests()); len(writes) != 1 || writes[0].Path != path || writes[0].Query.Get("dry_run") != "true" {
				t.Fatal("native importer preview was not sent once", writes)
			}
		})
	}
}

func TestTreeEditKeepsLatePermissionGuard(t *testing.T) {
	t.Parallel()
	server, base := nativeRefusalServer(t, map[string]string{"/api/trees/-": `{"id":"fake-tree","name":"Before"}`}, "PUT", "/api/trees/-", 403)
	_, _, err := execute(t, "", append(base, "tree", "edit", "-", "--name", "After", "--quota-people", "10", "--dry-run")...)
	var permission *gramps.PermissionError
	if !errors.As(err, &permission) || !strings.Contains(err.Error(), "EditTreeQuota") || len(mutations(server.Requests())) != 0 {
		t.Fatal("tree edit could be partly applied before its late permission refusal", err)
	}
}

func TestDesktopSyncMutationPermissionsComeFromServer(t *testing.T) {
	t.Parallel()
	server, base := nativeRefusalServer(t, nil, "POST", "/api/transactions/", 403)
	note := resource.Object{"handle": "new-note", "gramps_id": "N0001", "text": resource.Object{"string": "Synthetic note", "tags": []any{}}, "format": 0, "type": "Research", "private": false, "tag_list": []any{}, "change": 0}
	file := filepath.Join(t.TempDir(), "sync.json")
	testcheck.Require(t).Error(os.WriteFile(file, mustJSON(t, []resource.Object{grampsfake.Transaction(resource.Notes, nil, note)}), 0600))
	args := append(slices.Clone(base), "sync", "apply", file, "--target-tree", "fake-tree", "--baseline", "0")
	out, diag, err := execute(t, "", append(slices.Clone(args), "--dry-run")...)
	var preview resource.Object
	if err != nil || jsoninput.Decode([]byte(out), &preview) != nil {
		t.Fatal("sync review refused mutation permissions locally", out, diag, err)
	}
	args = append(args, "--expect", preview.Str("review_hash"), "--receipt", filepath.Join(t.TempDir(), "receipt.json"))
	_, _, err = execute(t, "", args...)
	var api *gramps.APIError
	if !errors.As(err, &api) || api.StatusCode != 403 {
		t.Fatal("sync permission did not come from the server", err)
	}
	if writes := mutations(server.Requests()); len(writes) != 1 || writes[0].Path != "/api/transactions/" {
		t.Fatal("sync dispatch was not sent once", writes)
	}
}
