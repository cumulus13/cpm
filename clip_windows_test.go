//go:build windows

package main

import (
	"fmt"
	"runtime"
	"sync"
	"testing"
	"time"
)

// canOpen reports whether another thread (standing in for another application) can open the clipboard.
func canOpen() bool {
	res := make(chan bool)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		for i := 0; i < 50; i++ {
			if r, _, _ := pOpenClipboard.Call(0); r != 0 {
				pCloseClipboard.Call()
				res <- true
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		res <- false
	}()
	return <-res
}

// Regression test for "cpm-tray locks the clipboard after a few hours": many goroutines read and
// write the clipboard concurrently; afterwards it must still be openable by another thread.
func TestClipboardNeverStaysLocked(t *testing.T) {
	if !canOpen() {
		t.Skip("clipboard not accessible in this session (non-interactive CI)")
	}
	old := runtime.GOMAXPROCS(2)
	defer runtime.GOMAXPROCS(old)
	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 300; i++ {
				if (g+i)%2 == 0 {
					_ = nativeClipboard(fmt.Sprintf("text %d/%d", g, i))
				} else {
					_, _, _ = platformReadClipboard()
				}
			}
		}(g)
	}
	wg.Wait()
	if !canOpen() {
		t.Fatal("clipboard left locked after concurrent use")
	}
	const want = "roundtrip ünïcødé ✓ 日本語"
	if err := nativeClipboard(want); err != nil {
		t.Fatal(err)
	}
	got, skip, err := platformReadClipboard()
	if err != nil || skip || got != want {
		t.Fatalf("roundtrip: %q skip=%v err=%v", got, skip, err)
	}
}
