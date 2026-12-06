//go:build !windows && !darwin

package main

import (
	"os"
	"path/filepath"
)

func desktopPath() string {
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		h, _ := os.UserHomeDir()
		base = filepath.Join(h, ".config")
	}
	return filepath.Join(base, "autostart", "cpm.desktop")
}

// autostartSet writes an XDG autostart entry (GNOME, KDE, XFCE, ...).
func autostartSet(exe, mode string, on bool) error {
	p := desktopPath()
	if !on {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	body := "[Desktop Entry]\nType=Application\nName=cpm\nComment=Clipboard manager\nExec=\"" + exe + "\" " + mode + "\nTerminal=false\nX-GNOME-Autostart-enabled=true\n"
	return os.WriteFile(p, []byte(body), 0o644)
}

func autostartStatus() (bool, string) {
	_, err := os.Stat(desktopPath())
	return err == nil, desktopPath()
}
