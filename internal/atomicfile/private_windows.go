package atomicfile

import (
	"errors"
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
	dacl := security.String()
	if !strings.HasPrefix(dacl, "D:P") || strings.Count(dacl, "(") != 1 || !strings.Contains(dacl, ";;;"+sid+")") {
		_ = windows.CloseHandle(handle)
		_ = os.Remove(path)
		return nil, errors.New("destination did not retain its owner-only ACL")
	}
	return os.NewFile(uintptr(handle), path), nil
}
