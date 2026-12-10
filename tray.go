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
	"time"

	"fyne.io/systray"
)

func init() {
	runtime.LockOSThread() // GUI toolkits on macOS need the main thread
	trayDefault = true
}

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
	if cfg.Remote.URL != "" { // configured as a client of another cpm server: share the clipboard
		return trayClient(cfg)
	}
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
	set := st.LoadSettings(cfg)
	monitor := systray.AddMenuItemCheckbox("Monitor clipboard (record everything)", "", set.MonitorEnabled)
	growl := systray.AddMenuItemCheckbox("Growl notifications", "", set.GrowlEnabled)
	systray.AddSeparator()
	quit := systray.AddMenuItem("Quit", "")

	toggle := func(item *systray.MenuItem, flip func(*Settings) bool) {
		for range item.ClickedCh {
			cur := st.LoadSettings(cfg)
			on := flip(&cur)
			if err := st.SaveSettings(cur); err != nil {
				logRecordErr(err)
				continue
			}
			if on {
				item.Check()
			} else {
				item.Uncheck()
			}
		}
	}
	go toggle(monitor, func(s *Settings) bool { s.MonitorEnabled = !s.MonitorEnabled; return s.MonitorEnabled })
	go toggle(growl, func(s *Settings) bool { s.GrowlEnabled = !s.GrowlEnabled; return s.GrowlEnabled })
	go func() {
		for range open.ClickedCh {
			openURL(url)
		}
	}()
	go func() {
		<-quit.ClickedCh
		systray.Quit()
	}()
}

// trayClient: tray icon + sync agent (no local server or database).
func trayClient(cfg *Config) int {
	ag, err := newAgent(cfg)
	if err != nil {
		logRecordErr(fmt.Errorf("tray: %w", err))
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	last := ""
	ag.logf = func(f string, v ...any) { // a GUI build has no console: keep problems in record.log
		if msg := fmt.Sprintf(f, v...); msg != last && strings.HasPrefix(msg, "disconnected") {
			last = msg
			logRecordErr(fmt.Errorf("sync: %s", msg))
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	go ag.run(ctx)
	systray.Run(func() {
		systray.SetIcon(trayIcon())
		systray.SetTitle("cpm")
		systray.SetTooltip("cpm clipboard sync - " + cfg.Remote.URL)
		open := systray.AddMenuItem("Open web UI", cfg.Remote.URL)
		systray.AddSeparator()
		apply := systray.AddMenuItemCheckbox("Apply clipboard from other devices", "", ag.applyRemote.Load())
		systray.AddSeparator()
		quit := systray.AddMenuItem("Quit", "")
		go func() {
			for range open.ClickedCh {
				openURL(cfg.Remote.URL)
			}
		}()
		go func() {
			for range apply.ClickedCh {
				on := !ag.applyRemote.Load()
				ag.applyRemote.Store(on)
				if on {
					apply.Check()
				} else {
					apply.Uncheck()
				}
			}
		}()
		go func() { <-quit.ClickedCh; systray.Quit() }()
	}, cancel)
	return 0
}
