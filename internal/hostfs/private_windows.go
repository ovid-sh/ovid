package hostfs

import (
	"crypto/rand"
	"os"
	"path/filepath"
	sys "syscall"
	"unsafe"
)

var (
	convertSD  = sys.NewLazyDLL("advapi32.dll").NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW")
	volumeInfo = sys.NewLazyDLL("kernel32.dll").NewProc("GetVolumeInformationByHandleW")
)

// A protected DACL blocks inheritable write grants from a shared parent.
func creationAttributes(inherit string, publicRead bool) (*sys.SecurityAttributes, error) {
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
	acl := "D:P(A;" + inherit + ";FA;;;" + sid + ")"
	if publicRead {
		// Everyone may read and traverse a 0755 directory.
		acl += "(A;OICI;FRFX;;;WD)"
	}
	sddl, err := sys.UTF16PtrFromString(acl)
	if err != nil {
		return nil, err
	}
	sa := new(sys.SecurityAttributes)
	sa.Length = uint32(unsafe.Sizeof(*sa))
	ok, _, err := convertSD.Call(uintptr(unsafe.Pointer(sddl)), 1, uintptr(unsafe.Pointer(&sa.SecurityDescriptor)), 0)
	if ok == 0 {
		return nil, err
	}
	return sa, nil
}

func checkVolume(h sys.Handle) error {
	var features uint32
	const persistentACLs = 8
	ok, _, err := volumeInfo.Call(uintptr(h), 0, 0, 0, 0, uintptr(unsafe.Pointer(&features)), 0, 0)
	if ok == 0 || features&persistentACLs == 0 {
		if ok == 0 {
			return err
		}
		return sys.ENOSYS
	}
	return nil
}

func CreatePrivate(path string) (*os.File, error) {
	p, err := sys.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	sa, err := creationAttributes("", false)
	if err != nil {
		return nil, err
	}
	defer sys.LocalFree(sys.Handle(sa.SecurityDescriptor))
	const readAttributes = 0x80
	h, err := sys.CreateFile(p, sys.GENERIC_WRITE|readAttributes, sys.FILE_SHARE_READ, sa, sys.CREATE_NEW, sys.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, err
	}
	if err := checkVolume(h); err != nil {
		sys.CloseHandle(h)
		os.Remove(path)
		return nil, err
	}
	return os.NewFile(uintptr(h), path), nil
}

func BuildDir() (string, error) {
	path := filepath.Join(os.TempDir(), "ovid-build-"+rand.Text())
	if err := CreateDir(path, 0700); err != nil {
		return "", err
	}
	return path, nil
}

// CreateDir supplies the DACL at creation, before any child can be written.
func CreateDir(path string, mode os.FileMode) error {
	if mode != 0700 && mode != 0755 {
		return sys.ENOSYS
	}
	p, err := sys.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	sa, err := creationAttributes("OICI", mode == 0755)
	if err != nil {
		return err
	}
	defer sys.LocalFree(sys.Handle(sa.SecurityDescriptor))
	if err = sys.CreateDirectory(p, sa); err != nil {
		return err
	}
	f, err := os.Open(path)
	if err == nil {
		err = checkVolume(sys.Handle(f.Fd()))
		f.Close()
	}
	if err != nil {
		os.Remove(path)
		return err
	}
	return nil
}

func Stage(path string) (*os.File, error) {
	return CreatePrivate(filepath.Join(filepath.Dir(path), "."+rand.Text()+".ovid-tmp"))
}

// ReplaceFileW preserves the destination DACL. Never retry a failed
// replacement with an overwriting rename that would discard that DACL.
func Publish(from, to string) error {
	src, err := sys.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	dst, err := sys.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	_, err = os.Lstat(to)
	if os.IsNotExist(err) {
		const writeThrough = 8
		ok, _, e := moveFileEx.Call(uintptr(unsafe.Pointer(src)), uintptr(unsafe.Pointer(dst)), writeThrough)
		if ok == 0 {
			return &os.LinkError{Op: "move", Old: from, New: to, Err: e}
		}
		return nil
	}
	if err != nil {
		return err
	}
	ok, _, err := replaceFile.Call(uintptr(unsafe.Pointer(dst)), uintptr(unsafe.Pointer(src)), 0, 0, 0, 0)
	if ok == 0 {
		return &os.LinkError{Op: "replace", Old: from, New: to, Err: err}
	}
	return nil
}

var replaceFile = sys.NewLazyDLL("kernel32.dll").NewProc("ReplaceFileW")
