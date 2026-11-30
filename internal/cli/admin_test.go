package cli

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/write/settings"
)

func TestAdminMutationRequestMapsFieldFlagsAndDefaults(t *testing.T) {
	t.Parallel()
	user := adminMutationOptions{admin: settings.AdminOptions{Input: settings.AdminInput{Kind: "user", Action: "edit", Target: "example", Patch: resource.Object{"email": "input@example.invalid", "unknown": true}}, DryRun: true}, fields: map[string]string{"role": "3", "new-name": "renamed", "full-name": "Example User"}}
	request := user.request()
	want := resource.Object{"email": "input@example.invalid", "unknown": true, "role": json.Number("3"), "name_new": "renamed", "full_name": "Example User"}
	if !reflect.DeepEqual(request.Input.Patch, want) || !request.DryRun || request.Input.Target != "example" {
		t.Fatal("user patch", request)
	}
	tree := adminMutationOptions{admin: settings.AdminOptions{Input: settings.AdminInput{Kind: "tree", Action: "create", Target: "example-tree", Patch: resource.Object{}}}, fields: map[string]string{"quota-people": "10"}}
	if patch := tree.request().Input.Patch; !reflect.DeepEqual(patch, resource.Object{"name": "example-tree", "quota_people": json.Number("10")}) {
		t.Fatal("tree patch", patch)
	}
	setting := adminMutationOptions{admin: settings.AdminOptions{Input: settings.AdminInput{Kind: "server-config", Action: "set", Target: "EXAMPLE", Patch: resource.Object{}}}, value: ""}
	if patch := setting.request().Input.Patch; !reflect.DeepEqual(patch, resource.Object{"value": ""}) {
		t.Fatal("setting patch", patch)
	}
}

func TestAdminMutationRequestLeavesInputPatchUnchanged(t *testing.T) {
	t.Parallel()
	input := resource.Object{"email": "input@example.invalid"}
	options := adminMutationOptions{admin: settings.AdminOptions{Input: settings.AdminInput{Kind: "user", Action: "edit", Target: "example", Patch: input}}, fields: map[string]string{"role": "3"}}
	first, second := options.request(), options.request()
	if !reflect.DeepEqual(input, resource.Object{"email": "input@example.invalid"}) || !reflect.DeepEqual(first.Input.Patch, second.Input.Patch) || first.Input.Patch["role"] != json.Number("3") {
		t.Fatal("request changed the input patch", input, first.Input.Patch)
	}
}

func TestUserRolesAcceptNamesInAnyCase(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	token := "header." + base64.RawURLEncoding.EncodeToString([]byte(`{"tree":"fake-tree","permissions":["ViewPrivate"]}`)) + ".signature"
	server.AcceptTokens(token)
	setEnv(t, "GRAMPS_TOKEN", token)
	server.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		switch r.URL.Path {
		case "/api/users/alex/":
			testcheck.Check(t).Result(fmt.Fprint(w, `{"name":"alex","email":"alex@example.invalid","role":1,"tree":"fake-tree"}`))
		case "/api/users/":
			testcheck.Check(t).Result(fmt.Fprint(w, `[]`))
		default:
			next(w, r)
		}
	})
	out, _, err := execute(t, "", append(slices.Clone(base), "users", "edit", "alex", "--role", "Editor", "--dry-run")...)
	if err != nil || !strings.Contains(out, `"role":3`) {
		t.Fatal("role name was not sent as its ID", out, err)
	}
	commandText(t, base, []string{"users", "edit", "alex", "--role", "Editor", "--dry-run"},
		"edit user alex", "Changes planned:", "member → editor", "Review hash:")
	if _, _, err := execute(t, "", append(slices.Clone(base), "users", "list", "--role", "GUEST,4")...); err != nil {
		t.Fatal(err)
	}
	if requests := server.Requests(); requests[len(requests)-1].Query.Get("role") != "0,4" {
		t.Fatal("list role filter was not sent as IDs", requests[len(requests)-1])
	}
	for _, args := range [][]string{{"users", "edit", "alex", "--role", "boss", "--dry-run"}, {"users", "list", "--role", "guest,boss"}} {
		before := len(server.Requests())
		_, _, err := execute(t, "", append(slices.Clone(base), args...)...)
		if ExitCode(err) != ExitUsage || !strings.Contains(err.Error(), "unconfirmed, disabled, guest, member, contributor, editor, owner, admin") || len(server.Requests()) != before {
			t.Fatal("unknown role name was not refused locally with the valid names", args, err)
		}
	}
}
