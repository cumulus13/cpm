package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"
)

// spawnRecord starts "cpm __record" detached so the CLI can exit right after
// the clipboard is set; the child does the DB write and Growl notification.
func spawnRecord(e Entry, noNotify bool) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	args := []string{"__record", "--ts", strconv.FormatInt(e.CreatedAt, 10)}
	if noNotify {
		args = append(args, "--no-notify")
	}
	cmd := exec.Command(exe, append(args, "--", e.Text)...)
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func cmdRecord(cfg *Config, args []string) int {
	var ts int64
	var noNotify bool
	var text string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--ts":
			if i+1 < len(args) {
				i++
				ts, _ = strconv.ParseInt(args[i], 10, 64)
			}
		case "--no-notify":
			noNotify = true
		case "--":
			if i+1 < len(args) {
				text = args[i+1]
			}
			i = len(args)
		}
	}
	if text == "" {
		return 2
	}
	e := newEntry(text)
	if ts > 0 {
		e.CreatedAt = ts
	}
	if err := record(cfg, e, noNotify, nil); err != nil {
		logRecordErr(err)
		return 1
	}
	return 0
}

// logRecordErr keeps background failures discoverable: <config dir>/record.log (capped).
func logRecordErr(err error) {
	p := filepath.Join(ConfigDir(), "record.log")
	if st, e := os.Stat(p); e == nil && st.Size() > 256<<10 {
		_ = os.Remove(p)
	}
	_ = os.MkdirAll(filepath.Dir(p), 0o700)
	f, e := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if e != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s %v\n", time.Now().Format(time.RFC3339), err)
}
