package main

import (
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
)

var version = "dev"

// trayDefault is set by the tray build: running it with no arguments starts the tray.
var trayDefault bool

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	enableVT()
	cfg, err := LoadConfig()
	if err != nil {
		fmt.Fprintln(os.Stderr, "config error:", err)
		return 2
	}
	ui := NewUI(cfg)
	if len(args) == 0 && trayDefault {
		return cmdTray(ui, cfg, nil)
	}
	if len(args) > 0 {
		switch args[0] {
		case "config":
			return cmdConfig(ui, cfg, args[1:])
		case "serve":
			return cmdServe(ui, cfg, args[1:])
		case "tui":
			return cmdTUI(ui, cfg, args[1:])
		case "history":
			return cmdHistory(ui, cfg, args[1:])
		case "token":
			return cmdToken(ui, cfg, args[1:])
		case "user":
			return cmdUser(ui, cfg, args[1:])
		case "__record":
			return cmdRecord(cfg, args[1:])
		case "sync":
			return cmdSync(ui, cfg, args[1:])
		case "tls":
			return cmdTLS(ui, cfg, args[1:])
		case "monitor":
			return cmdMonitor(ui, cfg, args[1:])
		case "autostart":
			return cmdAutostart(ui, cfg, args[1:])
		case "tray":
			return cmdTray(ui, cfg, args[1:])
		case "version":
			fmt.Printf("cpm %s (%s/%s, %s)\n", version, runtime.GOOS, runtime.GOARCH, runtime.Version())
			return 0
		case "help":
			usage(ui)
			return 0
		}
	}
	return cmdCopy(ui, cfg, args)
}

func usage(ui *UI) {
	h := ui.hi
	fmt.Printf(`%s %s - clipboard path manager

%s
  cpm                      copy the current directory
  cpm PATH                 copy cwd + PATH (absolute PATH is copied as-is)
  cpm P1 P2 [...]          P1 absolute      -> P1/P2
                           P1 exists in cwd -> cwd/P1/P2
                           otherwise        -> P1/P2 (as given)

%s
  -l, --linux       force POSIX separators        -L, --windows   force Windows separators
  -n, --no-copy     print only, skip clipboard    -q, --quiet     no output
      --no-history  do not record this copy       --no-notify     no Growl notification
  -h, --help        this help                     -V, --version
  --                stop flag parsing (to copy paths named like a subcommand)

%s
  cpm config init|show|path|set KEY VALUE
  cpm history [-n N] [-q TEXT]     recent copies (local DB or remote server)
  cpm serve [--listen ADDR]        web UI + REST API
  cpm tui [--url U] [--token T]    terminal client for the server
  cpm tray                         tray icon + server in one process (build with -tags tray)
  cpm sync [--no-apply]            share the clipboard with your other devices through a cpm server
  cpm tls init|fingerprint         self-signed certificate for internet use + the pin for clients
  cpm monitor                      foreground monitor mode: record everything copied by any app
  cpm autostart enable|disable|status [--serve|--sync]   start tray (or server/sync) at login, native per OS
  cpm token new [NAME]             create an API token (local DB)
  cpm user set NAME PASSWORD       create/update a web user (local DB)
  cpm version

Config: %s
`, ui.icon("📋", "#"), h("cpm "+version), h("Copy:"), h("Flags:"), h("Commands:"), ConfigPath())
}

func cmdCopy(ui *UI, cfg *Config, args []string) int {
	style := cfg.StyleValue()
	var paths []string
	var printOnly, quiet, noHist, noNotify, rest bool
	for _, a := range args {
		if rest || !strings.HasPrefix(a, "-") || a == "-" {
			paths = append(paths, a)
			continue
		}
		switch a {
		case "--":
			rest = true
		case "-h", "--help":
			usage(ui)
			return 0
		case "-V", "--version":
			fmt.Println("cpm", version)
			return 0
		case "-l", "--linux":
			style = StyleLinux
		case "-L", "--windows":
			style = StyleWindows
		case "-n", "--no-copy":
			printOnly = true
		case "-q", "--quiet":
			quiet = true
		case "--no-history":
			noHist = true
		case "--no-notify":
			noNotify = true
		default:
			fmt.Fprintf(os.Stderr, "%s unknown flag %q (see cpm -h)\n", ui.bad("error:"), a)
			return 2
		}
	}
	tr := newTrace()
	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, ui.bad("error:"), err)
		return 1
	}
	out := BuildPath(cwd, paths, style)
	if printOnly {
		fmt.Println(out)
		return 0
	}
	code := 0
	if err := CopyClipboard(out); err != nil {
		fmt.Fprintf(os.Stderr, "%s clipboard: %v\n", ui.bad(ui.icon("✖", "x")), err)
		code = 1
	} else if !quiet {
		fmt.Printf("%s %s\n", ui.ok(ui.icon("📋", "+")+" copied"), ui.hi(out))
	}
	tr.mark("clipboard")
	if code == 0 && !noHist && cfg.History {
		e := newEntry(out)
		// Default: hand history + Growl to a detached child so the CLI returns
		// immediately. CPM_SYNC=1 runs them inline (errors are then shown).
		if os.Getenv("CPM_SYNC") == "" && spawnRecord(e, noNotify) == nil {
			tr.mark("spawn")
		} else {
			if err := record(cfg, e, noNotify, tr); err != nil && !quiet {
				fmt.Fprintf(os.Stderr, "%s history: %v\n", ui.warn(ui.icon("⚠", "!")), err)
			}
			tr.mark("record")
		}
	}
	return code
}

func newEntry(text string) Entry {
	host, _ := os.Hostname()
	return Entry{UID: randHex(16), Device: host, Text: text, Kind: "path", Host: host, OS: runtime.GOOS, Source: "cli", CreatedAt: time.Now().Unix()}
}

func record(cfg *Config, e Entry, noNotify bool, tr *trace) error {
	if cfg.Remote.URL != "" { // server stores and notifies
		c, err := NewClientTLS(cfg, cfg.Remote.URL, cfg.Remote.Token)
		if err != nil {
			return err
		}
		return c.Add(e)
	}
	st, err := OpenStore(cfg)
	if err != nil {
		return err
	}
	defer st.Close()
	tr.mark("open-db")
	if err := st.Add(e); err != nil {
		return err
	}
	tr.mark("insert")
	set := st.LoadSettings(cfg)
	tr.mark("settings")
	if set.GrowlEnabled && !noNotify {
		err := NewGrowl(cfg, set.GrowlHost).Notify("cpm: copied", e.Text)
		tr.mark("growl")
		return err
	}
	return nil
}

func cmdConfig(ui *UI, cfg *Config, args []string) int {
	if len(args) == 0 {
		fmt.Println("usage: cpm config init [--force] | show | path | set KEY VALUE")
		return 2
	}
	switch args[0] {
	case "path":
		fmt.Println(ConfigPath())
	case "show":
		b, _ := json.MarshalIndent(cfg, "", "  ")
		fmt.Println(string(b))
	case "init":
		if _, err := os.Stat(ConfigPath()); err == nil && !(len(args) > 1 && args[1] == "--force") {
			fmt.Fprintf(os.Stderr, "%s exists (use --force to overwrite)\n", ConfigPath())
			return 1
		}
		if err := DefaultConfig().Save(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		fmt.Println(ui.ok(ui.icon("⚙️ ", "+")+"wrote"), ConfigPath())
	case "set":
		if len(args) != 3 {
			fmt.Println("usage: cpm config set KEY VALUE   (e.g. growl.enabled true, style windows)")
			return 2
		}
		if err := cfg.SetKey(args[1], args[2]); err != nil {
			fmt.Fprintln(os.Stderr, ui.bad("error:"), err)
			return 1
		}
		if err := cfg.Save(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		fmt.Println(ui.ok("saved"), args[1], "=", args[2])
	default:
		fmt.Fprintf(os.Stderr, "unknown config command %q\n", args[0])
		return 2
	}
	return 0
}

func cmdHistory(ui *UI, cfg *Config, args []string) int {
	q := Query{Page: 1, Per: 20}
	for i := 0; i+1 < len(args); i += 2 {
		switch args[i] {
		case "-n":
			q.Per, _ = strconv.Atoi(args[i+1])
		case "-q":
			q.Q = args[i+1]
		default:
			fmt.Fprintln(os.Stderr, "usage: cpm history [-n N] [-q TEXT]")
			return 2
		}
	}
	var items []Entry
	var err error
	if cfg.Remote.URL != "" {
		var c *Client
		if c, err = NewClientTLS(cfg, cfg.Remote.URL, cfg.Remote.Token); err == nil {
			items, _, err = c.List(q)
		}
	} else {
		var st *Store
		if st, err = OpenStore(cfg); err == nil {
			defer st.Close()
			items, _, err = st.List(q)
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, ui.bad("error:"), err)
		return 1
	}
	for _, e := range items {
		fmt.Printf("%s %s %s\n", ui.warn(fmt.Sprintf("%5d", e.ID)), ui.dim(time.Unix(e.CreatedAt, 0).Format("2006-01-02 15:04")), e.Text)
	}
	return 0
}

func cmdToken(ui *UI, cfg *Config, args []string) int {
	if len(args) == 0 || args[0] != "new" {
		fmt.Println("usage: cpm token new [NAME]")
		return 2
	}
	name := "cli"
	if len(args) > 1 {
		name = args[1]
	}
	st, err := OpenStore(cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, ui.bad("error:"), err)
		return 1
	}
	defer st.Close()
	raw, err := st.NewToken(name, 0)
	if err != nil {
		fmt.Fprintln(os.Stderr, ui.bad("error:"), err)
		return 1
	}
	fmt.Println(raw)
	fmt.Fprintln(os.Stderr, ui.dim("store it now; it cannot be shown again. Use: cpm config set remote.token <token>"))
	return 0
}

func cmdUser(ui *UI, cfg *Config, args []string) int {
	if len(args) != 3 || args[0] != "set" {
		fmt.Println("usage: cpm user set NAME PASSWORD")
		return 2
	}
	if len(args[2]) < 8 {
		fmt.Fprintln(os.Stderr, ui.bad("error:"), "password must be at least 8 characters")
		return 1
	}
	st, err := OpenStore(cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, ui.bad("error:"), err)
		return 1
	}
	defer st.Close()
	if err := st.SetUser(args[1], args[2]); err != nil {
		fmt.Fprintln(os.Stderr, ui.bad("error:"), err)
		return 1
	}
	fmt.Println(ui.ok("user saved:"), args[1])
	return 0
}
