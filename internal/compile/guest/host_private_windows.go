package guest

import (
	"os"
	sys "syscall"
	"unsafe"
)

var (
	convertSD  = sys.NewLazyDLL("advapi32.dll").NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW")
	volumeInfo = sys.NewLazyDLL("kernel32.dll").NewProc("GetVolumeInformationByHandleW")
)

func openHost(path string, flags int, mode os.FileMode) (*os.File, error) {
	if flags&os.O_CREATE == 0 || mode == 0666 {
		return os.OpenFile(path, flags, mode)
	}
	// Only exclusive creation guarantees that our DACL is applied. Never
	// open an existing, potentially shared file as a private temporary.
	if mode != 0600 || flags != os.O_CREATE|os.O_EXCL|os.O_WRONLY {
		return nil, sys.ENOSYS
	}
	p, err := sys.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	token, err := sys.OpenCurrentProcessToken()
	if err != nil {
		return nil, err
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return nil, err
	}
	sid, err := user.User.Sid.String()
	if err != nil {
		return nil, err
	}
	// Protected DACL, full access for the creating user only.
	sddl, err := sys.UTF16PtrFromString("D:P(A;;FA;;;" + sid + ")")
	if err != nil {
		return nil, err
	}
	var sa sys.SecurityAttributes
	sa.Length = uint32(unsafe.Sizeof(sa))
	ok, _, err := convertSD.Call(uintptr(unsafe.Pointer(sddl)), 1, uintptr(unsafe.Pointer(&sa.SecurityDescriptor)), 0)
	if ok == 0 {
		return nil, err
	}
	defer sys.LocalFree(sys.Handle(sa.SecurityDescriptor))
	const readAttributes = 0x80
	h, err := sys.CreateFile(p, sys.GENERIC_WRITE|readAttributes, sys.FILE_SHARE_READ, &sa, sys.CREATE_NEW, sys.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, err
	}
	var features uint32
	const persistentACLs = 8
	ok, _, err = volumeInfo.Call(uintptr(h), 0, 0, 0, 0, uintptr(unsafe.Pointer(&features)), 0, 0)
	if ok == 0 || features&persistentACLs == 0 {
		sys.CloseHandle(h)
		os.Remove(path)
		if ok == 0 {
			return nil, err
		}
		return nil, sys.ENOSYS
	}
	return os.NewFile(uintptr(h), path), nil
}
