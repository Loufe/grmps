package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/Loufe/grmps/internal/gramps"
)

func TestSessionsDoNotInheritSharedDirectoryAccess(t *testing.T) {
	directory := t.TempDir()
	shared, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := shared.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(directory, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, "custom-session.json")
	if err := os.WriteFile(path, []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := Save(path, Config{URL: "https://gramps.example.org", Tokens: gramps.Tokens{Access: "synthetic-secret"}}); err != nil {
			t.Fatal(err)
		}
		security, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		if err != nil {
			t.Fatal(err)
		}
		permissions := security.String()
		if !strings.HasPrefix(permissions, "D:P") || strings.Count(permissions, "(") != 1 || !strings.Contains(permissions, ";;;"+user.User.Sid.String()+")") {
			t.Fatal("session inherited access from the shared directory", permissions)
		}
	}
}
