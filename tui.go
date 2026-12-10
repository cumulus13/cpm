package main

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

func trunc(s string, n int) string {
	s = strings.NewReplacer("\r", " ", "\n", " ", "\t", " ").Replace(s)
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:max(n-1, 1)]) + "…"
}

func termWidth() int {
	if n, err := strconv.Atoi(os.Getenv("COLUMNS")); err == nil && n > 40 {
		return n
	}
	return 100
}

func prompt(r *bufio.Reader, label string) string {
	fmt.Print(label)
	s, _ := r.ReadString('\n')
	return strings.TrimSpace(s)
}

func cmdTUI(ui *UI, cfg *Config, args []string) int {
	base, token, user, pass := cfg.Remote.URL, cfg.Remote.Token, os.Getenv("CPM_USER"), os.Getenv("CPM_PASSWORD")
	if base == "" {
		base = "http://" + cfg.Server.Listen
	}
	for i := 0; i < len(args); i++ {
		next := func() string {
			if i+1 < len(args) {
				i++
				return args[i]
			}
			return ""
		}
		switch args[i] {
		case "--url":
			base = next()
		case "--token":
			token = next()
		case "--user":
			user = next()
		case "--password":
			pass = next()
		case "-h", "--help":
			fmt.Println("usage: cpm tui [--url URL] [--token TOKEN | --user NAME --password PASS]\nenv: CPM_USER, CPM_PASSWORD")
			return 0
		default:
			fmt.Fprintf(os.Stderr, "unknown argument %q\n", args[i])
			return 2
		}
	}
	in := bufio.NewReader(os.Stdin)
	c, err := NewClientTLS(cfg, base, token)
	if err != nil {
		fmt.Fprintln(os.Stderr, ui.bad("error:"), err)
		return 1
	}
	if token == "" {
		if user == "" {
			user = prompt(in, "user: ")
		}
		if pass == "" {
			pass = prompt(in, "password (input is visible): ")
		}
		if err := c.Login(user, pass); err != nil {
			fmt.Fprintln(os.Stderr, ui.bad("login failed:"), err)
			return 1
		}
	}
	q := Query{Page: 1, Per: 15}
	msg := ""
	var items []Entry
	var total int
	for {
		var err error
		items, total, err = c.List(q)
		if err != nil {
			fmt.Fprintln(os.Stderr, ui.bad("error:"), err)
			return 1
		}
		st, _ := c.Stats()
		fmt.Print("\x1b[2J\x1b[H")
		fmt.Printf("%s  %s  total %s  today %s  pinned %s  %s\n", ui.icon("📋", "#"), ui.hi("cpm"),
			ui.ok(strconv.FormatInt(st.Total, 10)), ui.ok(strconv.FormatInt(st.Today, 10)),
			ui.ok(strconv.FormatInt(st.Pinned, 10)), ui.dim(base))
		filt := ""
		if q.Q != "" {
			filt += " search=" + q.Q
		}
		if q.Source != "" {
			filt += " source=" + q.Source
		}
		if q.Pinned {
			filt += " pinned"
		}
		pages := max((total+q.Per-1)/q.Per, 1)
		fmt.Println(ui.dim(fmt.Sprintf("page %d/%d  %d entries%s", q.Page, pages, total, filt)))
		w := termWidth() - 34
		for _, e := range items {
			pin := " "
			if e.Pinned {
				pin = ui.icon("📌", "*")
			}
			fmt.Printf("%s%s %s %s %s\n", pin, ui.warn(fmt.Sprintf("%5d", e.ID)),
				ui.dim(time.Unix(e.CreatedAt, 0).Format("01-02 15:04")), ui.hi(fmt.Sprintf("%-8s", trunc(e.Source, 8))), trunc(e.Text, w))
		}
		if len(items) == 0 {
			fmt.Println(ui.dim("(no entries)"))
		}
		fmt.Println()
		if msg != "" {
			fmt.Println(msg)
			msg = ""
		}
		fmt.Println(ui.dim("n/p page · /text search · /  clear · s src filter · k pinned · c ID copy · d ID delete · t ID pin/unpin · v ID view · r refresh · q quit"))
		line := prompt(in, "> ")
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		id := int64(0)
		if len(f) > 1 {
			id, _ = strconv.ParseInt(f[1], 10, 64)
		}
		find := func() *Entry {
			for i := range items {
				if items[i].ID == id {
					return &items[i]
				}
			}
			return nil
		}
		switch {
		case f[0] == "q" || f[0] == "quit":
			return 0
		case f[0] == "n":
			if q.Page < pages {
				q.Page++
			}
		case f[0] == "p":
			if q.Page > 1 {
				q.Page--
			}
		case strings.HasPrefix(line, "/"):
			q.Q, q.Page = strings.TrimSpace(line[1:]), 1
		case f[0] == "s":
			q.Source, q.Page = "", 1
			if len(f) > 1 {
				q.Source = f[1]
			}
		case f[0] == "k":
			q.Pinned, q.Page = !q.Pinned, 1
		case f[0] == "c" || f[0] == "d" || f[0] == "t" || f[0] == "v":
			e := find()
			if e == nil {
				msg = ui.warn("id not on this page: ") + strconv.FormatInt(id, 10)
				break
			}
			switch f[0] {
			case "c":
				if err := CopyClipboard(e.Text); err != nil {
					msg = ui.bad("copy failed: ") + err.Error()
				} else {
					msg = ui.ok("copied ") + trunc(e.Text, 60)
				}
			case "d":
				if err := c.Delete(id); err != nil {
					msg = ui.bad(err.Error())
				}
			case "t":
				if err := c.Pin(id, !e.Pinned); err != nil {
					msg = ui.bad(err.Error())
				}
			case "v":
				msg = fmt.Sprintf("%s\n%s", ui.hi(fmt.Sprintf("#%d %s@%s (%s)", e.ID, e.Source, e.Host, e.OS)), e.Text)
			}
		case f[0] == "r":
		default:
			msg = ui.warn("unknown command")
		}
	}
}
