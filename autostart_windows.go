//go:build windows

package main

import (
	"errors"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

// Per-user autostart via the registry Run key, using advapi32 directly.
var (
	advapi32        = syscall.NewLazyDLL("advapi32.dll")
	pRegOpenKeyEx   = advapi32.NewProc("RegOpenKeyExW")
	pRegSetValueEx  = advapi32.NewProc("RegSetValueExW")
	pRegDeleteValue = advapi32.NewProc("RegDeleteValueW")
	pRegQueryValue  = advapi32.NewProc("RegQueryValueExW")
	pRegCloseKey    = advapi32.NewProc("RegCloseKey")
)

const (
	hkcu            = 0x80000001
	keySetValue     = 0x0002
	keyQueryValue   = 0x0001
	regSZ           = 1
	errFileNotFound = 2
	runKey          = `Software\Microsoft\Windows\CurrentVersion\Run`
	runName         = "cpm"
)

func openRun(access uintptr) (uintptr, error) {
	var h uintptr
	r, _, _ := pRegOpenKeyEx.Call(hkcu, uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(runKey))), 0, access, uintptr(unsafe.Pointer(&h)))
	if r != 0 {
		return 0, syscall.Errno(r)
	}
	return h, nil
}

func autostartSet(exe, mode string, on bool) error {
	h, err := openRun(keySetValue)
	if err != nil {
		return err
	}
	defer pRegCloseKey.Call(h)
	name := uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(runName)))
	if !on {
		r, _, _ := pRegDeleteValue.Call(h, name)
		if r != 0 && r != errFileNotFound {
			return syscall.Errno(r)
		}
		return nil
	}
	val := utf16.Encode([]rune(`"` + exe + `" ` + mode + "\x00"))
	r, _, _ := pRegSetValueEx.Call(h, name, 0, regSZ, uintptr(unsafe.Pointer(&val[0])), uintptr(len(val)*2))
	if r != 0 {
		return errors.New(syscall.Errno(r).Error())
	}
	return nil
}

func autostartStatus() (bool, string) {
	h, err := openRun(keyQueryValue)
	if err != nil {
		return false, ""
	}
	defer pRegCloseKey.Call(h)
	r, _, _ := pRegQueryValue.Call(h, uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(runName))), 0, 0, 0, 0)
	return r == 0, "HKCU\\" + runKey
}
