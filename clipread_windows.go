//go:build windows

package main

import (
	"errors"
	"sync"
	"time"
	"unicode/utf16"
	"unsafe"
)

var (
	pGetClipboardSeq  = user32.NewProc("GetClipboardSequenceNumber")
	pGetClipboardData = user32.NewProc("GetClipboardData")
	pIsFormatAvail    = user32.NewProc("IsClipboardFormatAvailable")
	pRegisterFormat   = user32.NewProc("RegisterClipboardFormatW")
	pLstrlenW         = kernel32.NewProc("lstrlenW")

	excludeOnce sync.Once
	excludeFmts []uintptr
)

// Formats that password managers set to say "do not monitor/record this copy".
func excludedFormats() []uintptr {
	excludeOnce.Do(func() {
		for _, n := range []string{"ExcludeClipboardContentFromMonitorProcessing", "Clipboard Viewer Ignore"} {
			var p *uint16
			p, _ = syscallUTF16Ptr(n)
			if id, _, _ := pRegisterFormat.Call(uintptr(unsafe.Pointer(p))); id != 0 {
				excludeFmts = append(excludeFmts, id)
			}
		}
	})
	return excludeFmts
}

// platformClipSeq: the clipboard sequence number changes on every clipboard update,
// so unchanged clipboards cost one cheap call and no clipboard access.
func platformClipSeq() (uint64, bool) {
	r, _, _ := pGetClipboardSeq.Call()
	return uint64(r), true
}

func platformReadClipboard() (string, bool, error) {
	opened := false
	for i := 0; i < 20; i++ {
		if r, _, _ := pOpenClipboard.Call(0); r != 0 {
			opened = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !opened {
		return "", false, errors.New("OpenClipboard failed")
	}
	defer pCloseClipboard.Call()
	for _, f := range excludedFormats() {
		if r, _, _ := pIsFormatAvail.Call(f); r != 0 {
			return "", true, nil
		}
	}
	if r, _, _ := pIsFormatAvail.Call(cfUnicodeText); r == 0 {
		return "", false, nil // not text (image, files, ...)
	}
	h, _, _ := pGetClipboardData.Call(cfUnicodeText)
	if h == 0 {
		return "", false, nil
	}
	p, _, _ := pGlobalLock.Call(h)
	if p == 0 {
		return "", false, errors.New("GlobalLock failed")
	}
	defer pGlobalUnlock.Call(h)
	n, _, _ := pLstrlenW.Call(p)
	if n == 0 {
		return "", false, nil
	}
	u := make([]uint16, n)
	pMoveMemory.Call(uintptr(unsafe.Pointer(&u[0])), p, n*2)
	return string(utf16.Decode(u)), false, nil
}
