package atomicfile

import (
	"path/filepath"
	"testing"

	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"golang.org/x/sys/windows"
)

func TestOwnerOnlyAcceptsOnlyAProtectedEntryForTheUser(t *testing.T) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sid := user.User.Sid.String()
	for _, tc := range []struct {
		sddl string
		ok   bool
	}{
		{"D:P(A;;FA;;;" + sid + ")", true},
		{"D:(A;;FA;;;" + sid + ")", false},
		{"D:P(A;;FA;;;WD)", false},
		{"D:P(D;;FA;;;" + sid + ")", false},
		{"D:P(A;;FA;;;" + sid + ")(A;;FA;;;WD)", false},
	} {
		security, err := windows.SecurityDescriptorFromString(tc.sddl)
		if err != nil {
			t.Fatal(err)
		}
		if err := OwnerOnly(security); (err == nil) != tc.ok {
			t.Error(tc.sddl, err)
		}
	}
}

func TestPrivateFileRefusesWindowsDevicesAndStreams(t *testing.T) {
	for _, path := range []string{"NUL", filepath.Join(t.TempDir(), "device.json:secret")} {
		if file, err := createPrivateFile(path); err == nil {
			testcheck.Check(t).Error(file.Close())
			t.Fatal("non-private output accepted", path)
		}
	}
}
