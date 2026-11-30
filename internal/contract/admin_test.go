package contract_test

import (
	"fmt"
	"strings"
	"testing"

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
