package main

import (
	"net"
	"strings"
	"testing"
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
			buf := make([]byte, 4096)
			n, _ := c.Read(buf)
			got <- string(buf[:n])
			c.Write([]byte("GNTP/1.0 -OK NONE\r\nResponse-Action: REGISTER\r\n\r\n"))
			c.Close()
		}
	}()
	if err := (&Growl{Addr: ln.Addr().String()}).Notify("t", "line1\nline2"); err != nil {
		t.Fatal(err)
	}
	reg, not := <-got, <-got
	if !strings.HasPrefix(reg, "GNTP/1.0 REGISTER NONE\r\n") || !strings.HasPrefix(not, "GNTP/1.0 NOTIFY NONE\r\n") {
		t.Fatalf("bad frames:\n%s\n%s", reg, not)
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
