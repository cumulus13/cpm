package main

import (
	"fmt"
	"os"
	"runtime"
)

func cmdAutostart(ui *UI, cfg *Config, args []string) int {
	usage := "usage: cpm autostart enable|disable|status [--serve|--sync]   (default mode: tray)"
	if len(args) == 0 {
		fmt.Println(usage)
		return 2
	}
	mode := "tray"
	for _, a := range args[1:] {
		if a == "--serve" {
			mode = "serve"
		} else if a == "--sync" {
			mode = "sync"
		} else {
			fmt.Println(usage)
			return 2
		}
	}
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, ui.bad("error:"), err)
		return 1
	}
	if runtime.GOOS == "android" {
		fmt.Fprintln(os.Stderr, "autostart is not available on Android; see docs/SERVICE.md (Termux)")
		return 1
	}
	switch args[0] {
	case "enable", "disable":
		if err := autostartSet(exe, mode, args[0] == "enable"); err != nil {
			fmt.Fprintln(os.Stderr, ui.bad("error:"), err)
			return 1
		}
		fmt.Println(ui.ok(args[0]+"d"), "autostart:", mode)
	case "status":
		on, where := autostartStatus()
		if on {
			fmt.Println(ui.ok("enabled"), where)
		} else {
			fmt.Println("disabled")
		}
	default:
		fmt.Println(usage)
		return 2
	}
	return 0
}
