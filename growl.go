package main

import (
	"errors"
	"net"
	"strings"
	"time"
	"unicode/utf8"
)

// Growl sends GNTP 1.0 (unencrypted, no password) notifications.
type Growl struct{ Addr string }

func gntpClean(s string, max int) string {
	s = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(s)
	if utf8.RuneCountInString(s) > max {
		r := []rune(s)
		s = string(r[:max]) + "..."
	}
	return s
}

func (g *Growl) send(payload string) error {
	addr := g.Addr
	if addr == "" {
		addr = "127.0.0.1"
	}
	if !strings.Contains(addr, ":") {
		addr += ":23053"
	}
	conn, err := net.DialTimeout("tcp", addr, 1500*time.Millisecond)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := conn.Write([]byte(payload)); err != nil {
		return err
	}
	var resp []byte
	buf := make([]byte, 1024)
	for !strings.Contains(string(resp), "\r\n\r\n") {
		n, err := conn.Read(buf)
		resp = append(resp, buf[:n]...)
		if err != nil {
			break
		}
	}
	if !strings.Contains(string(resp), "-OK") {
		return errors.New("growl: " + gntpClean(string(resp), 120))
	}
	return nil
}

func (g *Growl) Notify(title, text string) error {
	reg := "GNTP/1.0 REGISTER NONE\r\nApplication-Name: cpm\r\nNotifications-Count: 1\r\n\r\n" +
		"Notification-Name: clipboard\r\nNotification-Display-Name: Clipboard\r\nNotification-Enabled: True\r\n\r\n"
	if err := g.send(reg); err != nil {
		return err
	}
	n := "GNTP/1.0 NOTIFY NONE\r\nApplication-Name: cpm\r\nNotification-Name: clipboard\r\n" +
		"Notification-Title: " + gntpClean(title, 80) + "\r\nNotification-Text: " + gntpClean(text, 300) + "\r\n\r\n"
	return g.send(n)
}
