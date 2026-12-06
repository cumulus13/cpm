package main

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

func have(name string) bool { _, err := exec.LookPath(name); return err == nil }

func pipeTo(text string, name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Stdin = strings.NewReader(text)
	return cmd.Run()
}

// CopyClipboard copies text using the best backend for the platform and
// falls back to an OSC 52 terminal escape (works over SSH and in Termux).
func CopyClipboard(text string) error {
	if err := nativeClipboard(text); err == nil {
		return nil
	}
	var err error
	switch {
	case os.Getenv("TERMUX_VERSION") != "" || have("termux-clipboard-set"):
		if have("termux-clipboard-set") {
			if err = pipeTo(text, "termux-clipboard-set"); err == nil {
				return nil
			}
		}
	case runtime.GOOS == "windows":
		if have("powershell") {
			ps := "[Console]::InputEncoding=[Text.Encoding]::UTF8;Set-Clipboard -Value ([Console]::In.ReadToEnd().TrimEnd())"
			if err = pipeTo(text, "powershell", "-NoProfile", "-NonInteractive", "-Command", ps); err == nil {
				return nil
			}
		}
		if err = pipeTo(text, "clip"); err == nil {
			return nil
		}
	case runtime.GOOS == "darwin":
		if err = pipeTo(text, "pbcopy"); err == nil {
			return nil
		}
	default:
		switch {
		case os.Getenv("WAYLAND_DISPLAY") != "" && have("wl-copy"):
			if err = pipeTo(text, "wl-copy"); err == nil {
				return nil
			}
		case os.Getenv("DISPLAY") != "" && have("xclip"):
			if err = pipeTo(text, "xclip", "-selection", "clipboard"); err == nil {
				return nil
			}
		case os.Getenv("DISPLAY") != "" && have("xsel"):
			if err = pipeTo(text, "xsel", "--clipboard", "--input"); err == nil {
				return nil
			}
		case have("clip.exe"): // WSL
			if err = pipeTo(text, "clip.exe"); err == nil {
				return nil
			}
		}
	}
	if isTerminal(os.Stdout) {
		fmt.Fprintf(os.Stdout, "\x1b]52;c;%s\a", base64.StdEncoding.EncodeToString([]byte(text)))
		return nil
	}
	if err == nil {
		err = errors.New("no clipboard backend found (install xclip, wl-clipboard or termux-api)")
	}
	return err
}
