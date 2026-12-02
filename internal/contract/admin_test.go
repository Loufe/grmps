package contract_test

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestNativeAdministration(t *testing.T) {
	requireContract(t)
	s := startServerRole(t, 5)
	capabilities := s.command(t, "", "permissions")
	if capabilities.Obj("operations")["configuration_edit"] != true {
		t.Fatal("native scope discovery failed", capabilities)
	}
	first := s.confirmed(t, "", "tree", "settings", "edit", "-", "--input", `{"future_setting":{"keep":true},"precision":9223372036854775807}`)
	if first["verified"] != true {
		t.Fatal("native tree settings was not verified", first)
	}
	s.confirmed(t, "", "tree", "settings", "edit", "-", "--input", `{"theme":"dark"}`)
	stored := s.command(t, "", "tree", "settings", "get")
	if stored.Obj("future_setting")["keep"] != true || stored.Str("precision") != "9223372036854775807" {
		t.Fatal("unknown configuration or exact integer lost", stored)
	}
	repeat := s.confirmed(t, "", "tree", "settings", "edit", "-", "--input", `{"theme":"dark"}`)
	if repeat.Str("outcome") != "unchanged" {
		t.Fatal("native config no-op changed", repeat)
	}
	s.confirmed(t, "", "tree", "settings", "edit", "-", "--remove", "theme")
	s.confirmed(t, "", "server-settings", "set", "EMAIL_HOST", "--value", "example.invalid")
	secret := s.confirmed(t, "synthetic-password\n", "server-settings", "set", "EMAIL_HOST_PASSWORD", "--value", "@-", "--result", "diff")
	if strings.Contains(fmt.Sprint(secret), "synthetic-password") {
		t.Fatal("credential setting leaked")
	}
	all := s.command(t, "", "server-settings", "list")
	if all.Str("EMAIL_HOST_PASSWORD") != "[redacted]" {
		t.Fatal("native credentials were not redacted")
	}
	s.confirmed(t, "", "server-settings", "delete", "EMAIL_HOST")
	s.refusedByServer(t, "", 404, "server-settings", "set", "UNSUPPORTED_SETTING", "--value", "example.invalid")
	userPreview := s.command(t, "synthetic-user-password\n", "users", "create", "SyntheticGuest", "--email", "guest@example.invalid", "--full-name", "Synthetic Guest", "--role", "guest", "--password", "@-", "--dry-run")
	user := s.command(t, "synthetic-user-password\n", "users", "create", "SyntheticGuest", "--email", "guest@example.invalid", "--full-name", "Synthetic Guest", "--role", "guest", "--password", "@-", "--expect", userPreview.Str("review_hash"))
	if user["verified"] != true || user.Obj("result")["password_verified"] != false {
		t.Fatal("user verification claims incorrect", user)
	}
	s.refusedByServer(t, "synthetic-user-password\n", 409, "users", "create", "SyntheticGuest", "--email", "guest@example.invalid", "--full-name", "Synthetic Guest", "--role", "guest", "--password", "@-")
	s.confirmed(t, "", "users", "edit", "SyntheticGuest", "--full-name", "Edited Guest", "--role", "member", "--new-name", "SyntheticMember")
	got := s.command(t, "", "users", "get", "SyntheticMember")
	if got.Str("full_name") != "Edited Guest" || got.Str("role") != "1" {
		t.Fatal("native user changes differ", got)
	}
	s.confirmed(t, "", "users", "delete", "SyntheticMember")
	s.refusedByServer(t, "", 404, "users", "edit", "SyntheticMember", "--full-name", "Missing User")
	s.refusedByServer(t, "", 404, "users", "delete", "-")
	var listed resource.Object
	testcheck.Require(t).Error(jsoninput.Decode(s.run(t, "", "users", "list"), &listed))
	if listed.Str("count") != "1" {
		t.Fatal("native user deletion did not survive", listed)
	}
	for _, action := range []string{"repair", "migrate"} {
		result := s.confirmed(t, "", "tree", action)
		if result.Obj("result")["complete"] != true || result.Obj("result")["completion_verified"] != true || result["verified"] != false {
			t.Fatal("native maintenance certainty differs", action, result)
		}
		pending := s.command(t, "", "tree", "pending", "status")
		if pending["pending"] != false {
			t.Fatal("finished native maintenance retained fencing", pending)
		}
	}
}

// TestNativeAdministrationInputGaps documents the user input the pinned
// server stores changed or unusable, which validateAdminPatch refuses: it
// casts integer fields, accepts a role outside the permission table, which
// then fails the user's sign-in, replaces an empty tree with the caller's and
// strips a new username. A failure means upstream changed the behaviour;
// review the check and the administration-input server gap.
func TestNativeAdministrationInputGaps(t *testing.T) {
	requireContract(t)
	s := startServerRole(t, 5)
	send := func(method, path, body string) error {
		t.Helper()
		_, err := s.writer.Do(t.Context(), gramps.Request{Method: method, Path: path, Body: []byte(body)})
		return err
	}
	user := func(name string) resource.Object {
		t.Helper()
		var stored resource.Object
		response, err := s.client.Get(t.Context(), "users/"+name+"/", nil)
		if err != nil || jsoninput.Decode(response.Body, &stored) != nil {
			t.Fatal("user read failed", name, err)
		}
		return stored
	}
	if err := send("POST", "users/SyntheticCast/", `{"email":"cast@example.invalid","full_name":"Synthetic Cast","password":"synthetic-cast-password","role":"1","tree":""}`); err != nil {
		t.Fatal("pinned API no longer accepts a string role or an empty tree", err)
	}
	tree, err := s.client.TokenTree()
	if stored := user("SyntheticCast"); err != nil || stored.Str("role") != "1" || stored.Str("tree") != tree {
		t.Fatal("pinned API no longer casts a role or replaces an empty tree with the caller's", stored, err)
	}
	if err := send("PUT", "users/SyntheticCast/", `{"role":2.9,"name_new":"  SyntheticRenamed  "}`); err != nil {
		t.Fatal("pinned API no longer accepts a fractional role or a padded username", err)
	}
	if stored := user("SyntheticRenamed"); stored.Str("role") != "2" {
		t.Fatal("pinned API no longer truncates a role or strips a new username", stored)
	}
	if err := send("POST", "users/SyntheticRole/", `{"email":"role@example.invalid","full_name":"Synthetic Role","password":"synthetic-role-password","role":9}`); err != nil {
		t.Fatal("pinned API no longer accepts a role outside the permission table", err)
	}
	var refused *gramps.APIError
	if _, err := signIn(t, s.client.BaseURL(), 30*time.Second, "SyntheticRole", "synthetic-role-password"); !errors.As(err, &refused) || refused.StatusCode != http.StatusInternalServerError {
		t.Fatal("pinned API no longer fails the sign-in of a role outside the permission table", err)
	}
}

// TestNativeMultiTreeAdministrationGaps documents tree administration the
// pinned server applies partly or stores changed. A tree owner's rename is
// applied before the quota permission check refuses the same edit, which
// treePermissions checks first; tree creation drops min_role_ai without a
// nonzero quota and names an unnamed tree, renames are stored stripped and
// quotas are cast, which validateAdminPatch refuses. A failure means
// upstream changed the behaviour; review those checks and the tree
// administration order and administration input server gaps.
func TestNativeMultiTreeAdministrationGaps(t *testing.T) {
	requireContract(t)
	container, serverURL, _ := runContainer(t, "*", false)
	// A single-tree server creates the database directory with its tree; a
	// multi-tree one starts with no tree, and tree creation makes only the
	// tree's own directory inside it (dbmanager.py:153).
	docker(t, "", 30*time.Second, "exec", container, "sh", "-c", `mkdir -p "$GRAMPS_DATABASE_PATH"`)
	admin := login(t, serverURL, 30*time.Second, "SyntheticAdmin", addUser(t, container, "SyntheticAdmin", 5, ""))
	send := func(writer gramps.Writer, method, path, body string) (resource.Object, error) {
		t.Helper()
		response, err := writer.Do(t.Context(), gramps.Request{Method: method, Path: path, Body: []byte(body)})
		if err != nil {
			return nil, err
		}
		var value resource.Object
		if len(response.Body) > 0 && jsoninput.Decode(response.Body, &value) != nil {
			t.Fatal("invalid response", method, path)
		}
		return value, nil
	}
	read := func(tree string) resource.Object {
		t.Helper()
		var stored resource.Object
		response, err := admin.Client().Get(t.Context(), "trees/"+tree, nil)
		if err != nil || jsoninput.Decode(response.Body, &stored) != nil {
			t.Fatal("tree read failed", tree, err)
		}
		return stored
	}
	created, err := send(admin, "POST", "trees/", `{"name":"Synthetic tree"}`)
	if err != nil {
		t.Fatal("tree creation failed", err)
	}
	tree := created.Str("id")
	owner := login(t, serverURL, 30*time.Second, "SyntheticOwner", addUser(t, container, "SyntheticOwner", 4, tree))
	var refused *gramps.APIError
	if _, err := send(owner, "PUT", "trees/-", `{"name":"Renamed tree","quota_people":5}`); !errors.As(err, &refused) || refused.StatusCode != http.StatusForbidden {
		t.Fatal("owner tree quota edit was not refused", err)
	}
	if stored := read(tree); stored.Str("name") != "Renamed tree" {
		t.Fatal("pinned API no longer renames a tree before refusing its quota", stored)
	}
	if _, err := send(admin, "PUT", "trees/"+tree, `{"name":"  Padded tree  ","quota_people":"5"}`); err != nil {
		t.Fatal("pinned API no longer accepts a padded name or a string quota", err)
	}
	if stored := read(tree); stored.Str("name") != "Padded tree" || stored.Str("quota_people") != "5" {
		t.Fatal("pinned API no longer strips a rename or casts a quota", stored)
	}
	unnamed, err := send(admin, "POST", "trees/", `{"name":"","quota_media":0,"min_role_ai":2}`)
	if err != nil {
		t.Fatal("pinned API no longer creates a tree with an empty name", err)
	}
	if stored := read(unnamed.Str("id")); stored.Str("name") != "unnamed tree" || stored["min_role_ai"] != nil {
		t.Fatal("pinned API no longer names an unnamed tree or drops min_role_ai without a quota", stored)
	}
}
