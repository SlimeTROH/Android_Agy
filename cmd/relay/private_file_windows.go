package main

import (
	"fmt"
	"syscall"
	"unsafe"
)

var (
	advapi32                  = syscall.NewLazyDLL("advapi32.dll")
	convertSecurityDescriptor = advapi32.NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW")
	setFileSecurity           = advapi32.NewProc("SetFileSecurityW")
)

func protectPrivateFile(path string) error {
	token, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return err
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return err
	}
	sid, err := user.User.Sid.String()
	if err != nil {
		return err
	}
	// Restrict access to the creating account, SYSTEM and local administrators.
	sddl, err := syscall.UTF16PtrFromString("D:P(A;;FA;;;" + sid + ")(A;;FA;;;SY)(A;;FA;;;BA)")
	if err != nil {
		return err
	}
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	var descriptor syscall.Handle
	const sddlRevision = 1
	ok, _, callErr := convertSecurityDescriptor.Call(uintptr(unsafe.Pointer(sddl)), sddlRevision, uintptr(unsafe.Pointer(&descriptor)), 0)
	if ok == 0 {
		return fmt.Errorf("create private file security descriptor: %w", callErr)
	}
	defer syscall.LocalFree(descriptor)
	const protectedDACL = 0x80000004 // PROTECTED_DACL_SECURITY_INFORMATION | DACL_SECURITY_INFORMATION
	ok, _, callErr = setFileSecurity.Call(uintptr(unsafe.Pointer(name)), protectedDACL, uintptr(descriptor))
	if ok == 0 {
		return fmt.Errorf("set private file permissions: %w", callErr)
	}
	return nil
}
