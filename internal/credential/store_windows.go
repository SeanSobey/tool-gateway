package credential

import (
	"errors"
	"fmt"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The Windows Credential Manager, through advapi32 (CredReadW, CredWriteW,
// CredDeleteW, CredFree). Each secret is a generic credential kept for the
// current user on this machine.

var (
	advapi32       = windows.NewLazySystemDLL("advapi32.dll")
	procCredRead   = advapi32.NewProc("CredReadW")
	procCredWrite  = advapi32.NewProc("CredWriteW")
	procCredDelete = advapi32.NewProc("CredDeleteW")
	procCredFree   = advapi32.NewProc("CredFree")
)

const (
	credTypeGeneric         = 1
	credPersistLocalMachine = 2
	errorNotFound           = windows.Errno(1168) // ERROR_NOT_FOUND
)

// credentialW is CREDENTIALW.
type credentialW struct {
	Flags              uint32
	Type               uint32
	TargetName         *uint16
	Comment            *uint16
	LastWritten        windows.Filetime
	CredentialBlobSize uint32
	CredentialBlob     *byte
	Persist            uint32
	AttributeCount     uint32
	Attributes         uintptr
	TargetAlias        *uint16
	UserName           *uint16
}

// windowsStore is the Windows Credential Manager.
type windowsStore struct{}

// OSStore returns the operating system's credential store: the Windows
// Credential Manager.
func OSStore() Store { return windowsStore{} }

func (windowsStore) Get(target string) (string, error) {
	name, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return "", err
	}
	var cred *credentialW
	r, _, callErr := procCredRead.Call(uintptr(unsafe.Pointer(name)), credTypeGeneric, 0, uintptr(unsafe.Pointer(&cred)))
	if r == 0 {
		if errors.Is(callErr, errorNotFound) {
			return "", ErrNotFound
		}
		return "", fmt.Errorf("reading the Credential Manager: %v", callErr)
	}
	defer procCredFree.Call(uintptr(unsafe.Pointer(cred)))
	if cred.CredentialBlobSize == 0 || cred.CredentialBlob == nil {
		return "", ErrNotFound
	}
	blob := unsafe.Slice(cred.CredentialBlob, cred.CredentialBlobSize)
	return string(append([]byte(nil), blob...)), nil
}

func (windowsStore) Set(target, secret string) error {
	if err := CheckSecret(secret); err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	user, _ := windows.UTF16PtrFromString("tg")
	comment, _ := windows.UTF16PtrFromString("tg credential reference")
	blob := []byte(secret)
	cred := credentialW{
		Type:               credTypeGeneric,
		TargetName:         name,
		Comment:            comment,
		CredentialBlobSize: uint32(len(blob)),
		CredentialBlob:     &blob[0],
		Persist:            credPersistLocalMachine,
		UserName:           user,
	}
	r, _, callErr := procCredWrite.Call(uintptr(unsafe.Pointer(&cred)), 0)
	runtime.KeepAlive(blob)
	if r == 0 {
		return fmt.Errorf("writing the Credential Manager: %v", callErr)
	}
	return nil
}

func (windowsStore) Delete(target string) error {
	name, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	r, _, callErr := procCredDelete.Call(uintptr(unsafe.Pointer(name)), credTypeGeneric, 0)
	if r == 0 && !errors.Is(callErr, errorNotFound) {
		return fmt.Errorf("deleting from the Credential Manager: %v", callErr)
	}
	return nil
}
