package atomicfile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// createPrivateFile exclusively creates a new file with a protected owner-only
// DACL before any secret bytes exist. Filesystems that cannot retain the ACL
// are refused rather than inheriting shared-directory access.
func createPrivateFile(path string) (*os.File, error) {
	if strings.Contains(strings.TrimPrefix(path, filepath.VolumeName(path)), ":") {
		return nil, errors.New("private storage requires a regular file, not an alternate data stream")
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	sid := user.User.Sid.String()
	descriptor, err := windows.SecurityDescriptorFromString("O:" + sid + "D:P(A;;FA;;;" + sid + ")")
	if err != nil {
		return nil, err
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	attributes := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: descriptor}
	handle, err := windows.CreateFile(name, windows.GENERIC_WRITE|windows.READ_CONTROL, 0, &attributes, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, &os.PathError{Op: "create private file", Path: path, Err: err}
	}
	kind, typeErr := windows.GetFileType(handle)
	security, securityErr := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if typeErr != nil || kind != windows.FILE_TYPE_DISK || securityErr != nil {
		_ = windows.CloseHandle(handle)
		if kind == windows.FILE_TYPE_DISK {
			_ = os.Remove(path)
		}
		return nil, errors.New("destination cannot guarantee private regular-file storage")
	}
	if err := OwnerOnly(security); err != nil {
		_ = windows.CloseHandle(handle)
		_ = os.Remove(path)
		return nil, err
	}
	return os.NewFile(uintptr(handle), path), nil
}

// OwnerOnly fails unless security has a protected DACL whose one entry allows
// the current user. It compares SIDs rather than SDDL text, which names some
// accounts by alias, such as LA for the built-in administrator.
func OwnerOnly(security *windows.SECURITY_DESCRIPTOR) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	control, _, err := security.Control()
	if err != nil {
		return err
	}
	dacl, _, err := security.DACL()
	if err != nil {
		return err
	}
	if control&windows.SE_DACL_PROTECTED != 0 && dacl != nil && dacl.AceCount == 1 {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, 0, &ace); err != nil {
			return err
		}
		if ace.Header.AceType == windows.ACCESS_ALLOWED_ACE_TYPE && (*windows.SID)(unsafe.Pointer(&ace.SidStart)).Equals(user.User.Sid) {
			return nil
		}
	}
	return fmt.Errorf("destination did not retain its owner-only ACL: %s", security)
}
