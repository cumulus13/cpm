//go:build !windows

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"time"
)

// No change counter is available without CGO/X11 bindings: the monitor compares content.
func platformClipSeq() (uint64, bool) { return 0, false }

// platformReadClipboard uses the platform's own clipboard reader.
func platformReadClipboard() (string, bool, error) {
	var name string
	var args []string
	switch {
	case os.Getenv("TERMUX_VERSION") != "" || have("termux-clipboard-get"):
		name = "termux-clipboard-get"
	case runtime.GOOS == "darwin":
		name = "pbpaste"
	case os.Getenv("WAYLAND_DISPLAY") != "" && have("wl-paste"):
		name, args = "wl-paste", []string{"--no-newline"}
	case os.Getenv("DISPLAY") != "" && have("xclip"):
		name, args = "xclip", []string{"-selection", "clipboard", "-o"}
	case os.Getenv("DISPLAY") != "" && have("xsel"):
		name, args = "xsel", []string{"--clipboard", "--output"}
	default:
		return "", false, errors.New("no clipboard reader found (wl-paste, xclip, xsel, termux-api or pbpaste)")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) { // empty or non-text clipboard
			return "", false, nil
		}
		return "", false, err
	}
	return string(out), false, nil
}
