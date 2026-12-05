package main

import (
	"os"
	"runtime"
)

// UI decides colors/emoji and paints strings.
type UI struct{ Color, Emoji bool }

func isTerminal(f *os.File) bool {
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

func NewUI(cfg *Config) *UI {
	tty := isTerminal(os.Stdout)
	color := cfg.Color && tty && os.Getenv("NO_COLOR") == ""
	emoji := cfg.Emoji && tty && os.Getenv("TERM") != "dumb"
	if runtime.GOOS == "windows" && os.Getenv("WT_SESSION") == "" && os.Getenv("TERM_PROGRAM") == "" {
		emoji = false // legacy conhost renders emoji poorly
	}
	return &UI{Color: color, Emoji: emoji}
}

func (u *UI) paint(code, s string) string {
	if !u.Color {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}
func (u *UI) ok(s string) string   { return u.paint("1;32", s) }
func (u *UI) warn(s string) string { return u.paint("1;33", s) }
func (u *UI) bad(s string) string  { return u.paint("1;31", s) }
func (u *UI) dim(s string) string  { return u.paint("2", s) }
func (u *UI) hi(s string) string   { return u.paint("1;36", s) }
func (u *UI) icon(e, plain string) string {
	if u.Emoji {
		return e
	}
	return plain
}
