package main

import (
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func TestGrowlNotify(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	got := make(chan string, 2)
	go func() {
		for i := 0; i < 2; i++ {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
			b, _ := io.ReadAll(c)
			got <- string(b)
			c.SetReadDeadline(time.Time{})
			c.Write([]byte("GNTP/1.0 -OK NONE\r\nResponse-Action: REGISTER\r\n\r\n"))
			c.Close()
		}
	}()
	if err := (&Growl{Addr: ln.Addr().String(), Icon: []byte("PNGDATA")}).Notify("t", "line1\nline2"); err != nil {
		t.Fatal(err)
	}
	reg, not := <-got, <-got
	if !strings.HasPrefix(reg, "GNTP/1.0 REGISTER NONE\r\n") || !strings.HasPrefix(not, "GNTP/1.0 NOTIFY NONE\r\n") {
		t.Fatalf("bad frames:\n%s\n%s", reg, not)
	}
	if !strings.Contains(not, "Notification-Icon: x-growl-resource://") || !strings.Contains(not, "Length: 7\r\n\r\nPNGDATA\r\n\r\n") || !strings.Contains(reg, "Application-Icon: x-growl-resource://") {
		t.Fatalf("icon resource missing:\n%q\n%q", reg, not)
	}
	if !strings.Contains(not, "Notification-Text: line1 line2\r\n") {
		t.Fatalf("newline not sanitized: %q", not)
	}
}

func TestConfigSetKey(t *testing.T) {
	c := DefaultConfig()
	if err := c.SetKey("growl.enabled", "true"); err != nil || !c.Growl.Enabled {
		t.Fatal(err, c.Growl.Enabled)
	}
	if err := c.SetKey("retention.days", "30"); err != nil || c.Retention.Days != 30 {
		t.Fatal(err)
	}
	if err := c.SetKey("style", "windows"); err != nil || c.StyleValue() != StyleWindows {
		t.Fatal(err)
	}
	if c.SetKey("nope.x", "1") == nil || c.SetKey("retention.days", "abc") == nil {
		t.Fatal("expected errors")
	}
}
