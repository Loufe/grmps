package atomicfile

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"golang.org/x/sys/windows"
)

func TestPrivateFileHasProtectedOwnerOnlyACL(t *testing.T) {
	file, err := createPrivateFile(filepath.Join(t.TempDir(), "device.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { testcheck.Check(t).Error(file.Close()) }()
	sd, err := windows.GetSecurityInfo(windows.Handle(file.Fd()), windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	dacl := sd.String()
	if !strings.HasPrefix(dacl, "D:P") || strings.Count(dacl, "(") != 1 || !strings.Contains(dacl, ";;;"+user.User.Sid.String()+")") {
		t.Fatal("sync credential inherited access beyond its owner", dacl)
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
