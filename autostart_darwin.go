//go:build darwin

package main

import (
	"os"
	"path/filepath"
)

func plistPath() string {
	h, _ := os.UserHomeDir()
	return filepath.Join(h, "Library", "LaunchAgents", "com.cumulus13.cpm.plist")
}

// autostartSet writes a LaunchAgent; launchd loads it at the next login.
func autostartSet(exe, mode string, on bool) error {
	p := plistPath()
	if !on {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	body := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>com.cumulus13.cpm</string>
<key>ProgramArguments</key><array><string>` + exe + `</string><string>` + mode + `</string></array>
<key>RunAtLoad</key><true/>
</dict></plist>
`
	return os.WriteFile(p, []byte(body), 0o644)
}

func autostartStatus() (bool, string) {
	_, err := os.Stat(plistPath())
	return err == nil, plistPath()
}
