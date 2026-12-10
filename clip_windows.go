//go:build windows

package main

import (
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	pOpenClipboard  = user32.NewProc("OpenClipboard")
	pCloseClipboard = user32.NewProc("CloseClipboard")
	pEmptyClipboard = user32.NewProc("EmptyClipboard")
	pSetClipboard   = user32.NewProc("SetClipboardData")
	pGlobalAlloc    = kernel32.NewProc("GlobalAlloc")
	pGlobalLock     = kernel32.NewProc("GlobalLock")
	pGlobalUnlock   = kernel32.NewProc("GlobalUnlock")
	pGlobalFree     = kernel32.NewProc("GlobalFree")
	pMoveMemory     = kernel32.NewProc("RtlMoveMemory")
)

const (
	cfUnicodeText = 13
	gmemMoveable  = 0x0002
)

var errClipboardBusy = errors.New("clipboard is busy (another application keeps it open)")

// withClipboard runs fn while the clipboard is open.
//
// OpenClipboard and CloseClipboard MUST run on the same OS thread: Windows binds the open
// clipboard to the opening thread, and CloseClipboard from another thread fails, which leaves the
// clipboard locked for every application until this process exits. Go may move a goroutine to a
// different OS thread between two syscalls (measured: ~1% of open->close sequences), so the thread
// is pinned for the whole sequence. The clipboard is held only for the duration of fn.
func withClipboard(fn func() error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	opened := false
	for i := 0; i < 50; i++ { // up to ~0.5 s: another app may hold it briefly
		if r, _, _ := pOpenClipboard.Call(0); r != 0 {
			opened = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !opened {
		return errClipboardBusy
	}
	defer closeClipboard()
	return fn()
}

func closeClipboard() {
	for i := 0; i < 3; i++ {
		if r, _, _ := pCloseClipboard.Call(); r != 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	logRecordErr(errors.New("CloseClipboard failed: the clipboard may stay locked until cpm exits"))
}

// nativeClipboard sets CF_UNICODETEXT through the Win32 API (no external process). The data is
// prepared before the clipboard is opened so it stays open for as short a time as possible.
func nativeClipboard(text string) error {
	u := utf16.Encode([]rune(text + "\x00"))
	size := uintptr(len(u) * 2)
	h, _, err := pGlobalAlloc.Call(gmemMoveable, size)
	if h == 0 {
		return fmt.Errorf("GlobalAlloc: %v", err)
	}
	p, _, err := pGlobalLock.Call(h)
	if p == 0 {
		pGlobalFree.Call(h)
		return fmt.Errorf("GlobalLock: %v", err)
	}
	pMoveMemory.Call(p, uintptr(unsafe.Pointer(&u[0])), size)
	pGlobalUnlock.Call(h)

	err = withClipboard(func() error {
		if r, _, e := pEmptyClipboard.Call(); r == 0 {
			return fmt.Errorf("EmptyClipboard: %v", e)
		}
		if r, _, e := pSetClipboard.Call(cfUnicodeText, h); r == 0 {
			return fmt.Errorf("SetClipboardData: %v", e)
		}
		return nil
	})
	if err != nil {
		pGlobalFree.Call(h) // not handed to the system
		return err
	}
	return nil // the system owns h now
}
