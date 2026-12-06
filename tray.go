//go:build tray

package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"fyne.io/systray"
)

func init() {
	runtime.LockOSThread() // GUI toolkits on macOS need the main thread
	trayDefault = true
}

const recentSlots = 5

// trayIcon returns PNG, or on Windows an ICO container wrapping the PNG (Vista+).
func trayIcon() []byte {
	if runtime.GOOS != "windows" {
		return defaultIcon
	}
	var b bytes.Buffer
	b.Write([]byte{0, 0, 1, 0, 1, 0})                     // ICONDIR: reserved, type=icon, count=1
	b.Write([]byte{128, 128, 0, 0})                       // width, height (128x128), colors, reserved
	_ = binary.Write(&b, binary.LittleEndian, uint16(1))  // planes
	_ = binary.Write(&b, binary.LittleEndian, uint16(32)) // bpp
	_ = binary.Write(&b, binary.LittleEndian, uint32(len(defaultIcon)))
	_ = binary.Write(&b, binary.LittleEndian, uint32(22)) // data offset
	b.Write(defaultIcon)
	return b.Bytes()
}

func openURL(u string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", u)
	case "darwin":
		cmd = exec.Command("open", u)
	default:
		cmd = exec.Command("xdg-open", u)
	}
	_ = cmd.Start()
}

func cmdTray(ui *UI, cfg *Config, args []string) int {
	st, err := OpenStore(cfg)
	if err != nil {
		logRecordErr(fmt.Errorf("tray: %w", err))
		fmt.Fprintln(os.Stderr, "db error:", err)
		return 1
	}
	if pw, err := ensureAdmin(st); err == nil && pw != "" {
		// no console in a GUI build: leave the first-run password in a file
		p := filepath.Join(ConfigDir(), "admin-password.txt")
		_ = os.WriteFile(p, []byte("user: admin\npassword: "+pw+"\n(delete this file after changing it: cpm user set admin NEWPASS)\n"), 0o600)
	}
	scheme := "http://"
	if cfg.Server.TLSCert != "" {
		scheme = "https://"
	}
	url := scheme + cfg.Server.Listen

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	ready := make(chan struct{})
	go func() {
		err := serveMain(ctx, cfg, cfg.Server.Listen, st)
		if err != nil { // e.g. port in use because another cpm is already running
			logRecordErr(fmt.Errorf("server: %w", err))
			<-ready
			systray.Quit()
		}
		close(done)
	}()

	systray.Run(func() { close(ready); trayReady(cfg, st, url) }, func() {
		cancel()
		select {
		case <-done:
		case <-time.After(6 * time.Second):
		}
		st.Close()
	})
	return 0
}

func trayReady(cfg *Config, st *Store, url string) {
	systray.SetIcon(trayIcon())
	systray.SetTitle("cpm")
	systray.SetTooltip("cpm clipboard manager - " + url)

	open := systray.AddMenuItem("Open web UI", url)
	systray.AddSeparator()
	hdr := systray.AddMenuItem("Recent copies (click to copy)", "")
	hdr.Disable()
	slots := make([]*systray.MenuItem, recentSlots)
	for i := range slots {
		slots[i] = systray.AddMenuItem("-", "")
		slots[i].Hide()
	}
	systray.AddSeparator()
	growl := systray.AddMenuItemCheckbox("Growl notifications", "", st.LoadSettings(cfg).GrowlEnabled)
	systray.AddSeparator()
	quit := systray.AddMenuItem("Quit", "")

	var mu sync.Mutex
	var recent []Entry
	for i := range slots {
		i := i
		go func() {
			for range slots[i].ClickedCh {
				mu.Lock()
				var text string
				if i < len(recent) {
					text = recent[i].Text
				}
				mu.Unlock()
				if text != "" {
					_ = CopyClipboard(text)
				}
			}
		}()
	}
	go func() {
		for range open.ClickedCh {
			openURL(url)
		}
	}()
	go func() {
		for range growl.ClickedCh {
			set := st.LoadSettings(cfg)
			set.GrowlEnabled = !set.GrowlEnabled
			if err := st.SaveSettings(set); err != nil {
				logRecordErr(err)
				continue
			}
			if set.GrowlEnabled {
				growl.Check()
			} else {
				growl.Uncheck()
			}
		}
	}()
	go func() {
		<-quit.ClickedCh
		systray.Quit()
	}()
	go func() {
		sig := ""
		for {
			items, _, err := st.List(Query{Page: 1, Per: recentSlots})
			if err == nil {
				ns := fmt.Sprint(len(items))
				for _, e := range items {
					ns += fmt.Sprintf("|%d", e.ID)
				}
				if ns != sig {
					sig = ns
					mu.Lock()
					recent = items
					mu.Unlock()
					for i, s := range slots {
						if i < len(items) {
							s.SetTitle(trunc(strings.TrimSpace(items[i].Text), 60))
							s.Show()
						} else {
							s.Hide()
						}
					}
				}
			}
			time.Sleep(2 * time.Second)
		}
	}()
}
