package endpoint

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

// TestIdentityEncodesLikeItsSavedObject pins the encoding that saved receipts
// and review hashes hold: the sorted object the identity used to be.
func TestIdentityEncodesLikeItsSavedObject(t *testing.T) {
	user := resource.Object{"name": "Synthetic <Admin> & Co", "id": json.Number("9007199254740993"), "email": nil}
	for _, permissions := range [][]string{{"ImportFile", "ViewPrivate"}, {}} {
		identity := Identity{Permissions: permissions, Server: "https://gramps.example.invalid", Tree: "tree-1", User: user}
		object := resource.Object{"user": map[string]any(user), "permissions": permissions, "tree": "tree-1", "server": "https://gramps.example.invalid"}
		for name, pair := range map[string][2]any{
			"top level": {identity, object},
			"nested":    {struct{ Identity Identity }{identity}, struct{ Identity resource.Object }{object}},
		} {
			got, gotErr := resource.Encode(pair[0])
			want, wantErr := resource.Encode(pair[1])
			if gotErr != nil || wantErr != nil || string(got) != string(want) {
				t.Fatal("identity encoding changed", name, string(got), string(want), gotErr, wantErr)
			}
		}
		encoded, err := resource.Encode(identity)
		if err != nil {
			t.Fatal(err)
		}
		var decoded Identity
		if err := jsoninput.DecodeStrict(encoded, &decoded); err != nil {
			t.Fatal(err)
		}
		if again, err := resource.Encode(decoded); err != nil || string(again) != string(encoded) {
			t.Fatal("identity changed in a strict round trip", string(again), string(encoded), err)
		}
	}
}

func TestIdentityRequireRefusesMissingAndUnknownOperations(t *testing.T) {
	identity := Identity{Permissions: []string{"ImportFile", "ViewPrivate"}}
	if err := identity.Require("native_import"); err != nil {
		t.Fatal("permitted operation refused", err)
	}
	var permission *gramps.PermissionError
	if err := identity.Require("native_restore"); !errors.As(err, &permission) || err.Error() != "native restore requires native BatchDeleteObjects permission; check this account's role and token scope" {
		t.Fatal("missing permission not refused", err)
	}
	if err := identity.Require("native_imprt"); err == nil || errors.As(err, &permission) {
		t.Fatal("unknown operation permitted", err)
	}
}
