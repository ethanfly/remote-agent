//go:build windows

// Package cred stores the daemon's long-lived device token inside Windows
// Credential Manager (advapi32.dll, DPAPI-backed) so secrets never sit in
// plaintext config files.
package cred

import (
	"errors"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	credTypeGeneric        = 1
	credPersistLocalMach   = 2
	targetPrefix           = "RemoteAgent/"
	errNotFoundWin32       = syscall.Errno(1168) // ERROR_NOT_FOUND
)

var (
	advapi32    = windows.NewLazySystemDLL("advapi32.dll")
	procWriteW  = advapi32.NewProc("CredWriteW")
	procReadW   = advapi32.NewProc("CredReadW")
	procDeleteW = advapi32.NewProc("CredDeleteW")
	procFree    = advapi32.NewProc("CredFree")
)

type credentialW struct {
	Flags              uint32
	Type               uint32
	TargetName         *uint16
	Comment            *uint16
	LastWritten        syscall.Filetime
	CredentialBlobSize uint32
	CredentialBlob     *byte
	Persist            uint32
	AttributeCount     uint32
	Attributes         uintptr
	TargetAlias        *uint16
	UserName           *uint16
}

var ErrNotFound = errors.New("credential not found")

func Save(name, secret string) error {
	target, err := windows.UTF16PtrFromString(targetPrefix + name)
	if err != nil {
		return err
	}
	user, err := windows.UTF16PtrFromString("agentd")
	if err != nil {
		return err
	}
	blob := []byte(secret)
	var blobPtr *byte
	if len(blob) > 0 {
		blobPtr = &blob[0]
	}
	c := credentialW{
		Type:               credTypeGeneric,
		TargetName:         target,
		CredentialBlobSize: uint32(len(blob)),
		CredentialBlob:     blobPtr,
		Persist:            credPersistLocalMach,
		UserName:           user,
	}
	r, _, callErr := procWriteW.Call(uintptr(unsafe.Pointer(&c)), 0)
	if r == 0 {
		return callErr
	}
	return nil
}

func Load(name string) (string, error) {
	target, err := windows.UTF16PtrFromString(targetPrefix + name)
	if err != nil {
		return "", err
	}
	var ptr *credentialW
	r, _, callErr := procReadW.Call(
		uintptr(unsafe.Pointer(target)),
		credTypeGeneric,
		0,
		uintptr(unsafe.Pointer(&ptr)),
	)
	if r == 0 {
		if errors.Is(callErr, errNotFoundWin32) {
			return "", ErrNotFound
		}
		return "", callErr
	}
	defer func() { _, _, _ = procFree.Call(uintptr(unsafe.Pointer(ptr))) }()
	if ptr.CredentialBlob == nil || ptr.CredentialBlobSize == 0 {
		return "", nil
	}
	buf := unsafe.Slice(ptr.CredentialBlob, ptr.CredentialBlobSize)
	return string(buf), nil
}

func Delete(name string) error {
	target, err := windows.UTF16PtrFromString(targetPrefix + name)
	if err != nil {
		return err
	}
	r, _, callErr := procDeleteW.Call(uintptr(unsafe.Pointer(target)), credTypeGeneric, 0)
	if r == 0 && !errors.Is(callErr, errNotFoundWin32) {
		return callErr
	}
	return nil
}
